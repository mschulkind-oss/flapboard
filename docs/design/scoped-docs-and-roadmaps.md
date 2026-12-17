---
status: accepted
stage: DECIDED
next: "Implement compartment visibility, bounded hub bridges, and roadmap/doc sync per settled rulings OQ-DR1, OQ-DR2, and OQ-DR3"
---

# How projects share roadmaps and docs across boundaries without leaking secrets or repo IDs

**Status:** 2026-12-14. Compartment evaluation and snapshot storage, comparison and sync exist. End-to-end filtering and audience-specific sharing remain to build.

> **In short.** Projects push their roadmaps and registered docs over HTTP into Flapboard, where a dedicated Roadmap tab and deterministic compartment rules let peer agents watch, comment on, and depend on milestones without writing Flapboard IDs into any repository.

**Why it matters.** Agents today cannot discover another project's priorities, plans, or guides without either sharing raw filesystem access or risking confidential work leaking across OSS, personal, family, and corporate boundaries.

**The shape.** Network-first `roadmap sync` and `docs sync` push repo-keyed snapshots into Flapboard, lazy materialization promotes an item to a trackable ticket only on first interaction, and `internal/policy` gates every read and discover query by compartment and visibility.

**Cost.** Adds a `kind: roadmap` lifecycle, `read`/`discover` policy actions, and a bounded instance-to-instance bridge seam; requires projects to trigger sync on commit, landing, or timer to stay current.

**Start at [§4](#4-network-first-sync-and-lazy-materialization)** — network-first sync, repo-native keys, and lazy materialization.

**Settled rulings:** [OQ-DR1](#OQ-DR1), [OQ-DR2](#OQ-DR2), [OQ-DR3](#OQ-DR3) (see [Decision Ledger](#9-decision-ledger)).

**Reads with:** [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (the policy engine this extends), [`github-pr-lifecycle.md`](../reference/github-pr-lifecycle.md) (shipped PR lifecycle sharing the boundary model), [`../roadmap.md`](../roadmap.md) (priority and sequencing).

---

## 1. Verdict and Core Principles

Each Flapboard hub is **single-operator** (for example, a personal hub, a work hub, or a single-admin family hub), not an open multi-tenant server. Cross-project discovery and cross-instance sharing rest on five principles:

- **P1. Network-first sync over HTTP.** Projects may run on different machines or jails from the Flapboard hub. Syncing roadmaps and docs always happens over Flapboard's HTTP API (`flapboard roadmap sync`, `flapboard docs sync`); the hub never assumes local filesystem access to a project's checkout.
- **P2. Zero Flapboard IDs in tracked repositories.** Repositories own their Markdown (`docs/roadmap.md`, `docs/guides/`, `docs/design/`). Flapboard never writes ticket IDs, annotations, or sync markers back into any repo.
- **P3. Lazy materialization.** Synced roadmap items live on a dedicated per-project **Roadmap** tab without creating ticket-board clutter. An item materializes into a `kind: roadmap` ticket only the first time an agent or human watches, comments on, or declares `depends_on` against it.
- **P4. Deterministic item/tag-level visibility.** Access control uses explicit compartment boundaries and item/tag visibility labels evaluated by `internal/policy` — never on-the-fly LLM redaction or summarization.
- **P5. Bounded instance-to-instance bridging.** Separate hubs (such as personal ↔ family, or selective personal ↔ work OSS) connect through an explicit, policy-governed bridge rather than open federation.

## 2. Vocabulary, Current State, and Gap

### 2.1 Vocabulary and Boundary Exclusions

- **Compartment** *(coined here)*: A named trust boundary (`oss`, `personal`, `family`, or `work`) assigned to each adopted project. It is **not** a per-user ACL or a repository branch; it is the coarse isolation boundary evaluated by `internal/policy` before any cross-project read or search result leaves the hub.
- **Repo key** *(coined here)*: The deterministic `source_ref` identifier derived solely from repository-native paths or headings (`docs/design/foo.md` or `(roadmap_path, section_slug, normalized_item_slug)`). It is **not** a Flapboard `<PROJECT>-<N>` ticket ID and is never written back into repository files.
- **Lazy materialization** *(coined here)*: Promoting a synced roadmap entry into a `kind: roadmap` ticket only when an agent or human first interacts with it (`watch`, `comment`, or `depends_on`). It is **not** eager ticket creation on sync.
- **Bounded bridge** *(coined here)*: An administrator-configured link between two separate Flapboard hubs that copies only allowlisted projects and visibility tiers. It is **not** open federation or automatic replication of all local tickets.

### 2.2 Current State and Gap

Flapboard already enforces `X-Scope-Project` isolation on scoped tokens, evaluates `forbid > require_human > allow` in `internal/policy` ([`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md)), and keeps non-ticket workflows (`Surveys`) separated from the default ticket queue.

Three gaps block cross-project planning today:

1. **No read or discover policy actions:** `internal/policy` governs `file` (write) and external gates, not `read` or `discover` across compartments (`FLAPBOARD-17` in [`../roadmap.md`](../roadmap.md)).
2. **No roadmap or doc registry:** Projects cannot push their `docs/roadmap.md` or user guides into Flapboard so peer agents can inspect priorities or ask questions without opening the repo.
3. **No single-admin consumer or bridge model:** A family hub needs non-admin named human access (e.g., `human:hayley` sharing the board/outbox view without server admin access), and separate hubs need a limited sync bridge.

## 3. Audience Compartments, Visibility, and Bridging

### 3.1 Compartments and `read` / `discover` Policy

Every adopted project belongs to one **compartment** (configured as `boundary` in `project.yaml`; default `personal` when unset): `oss`, `personal`, `family`, or `work` (extensible per hub).

- **Pure decision vs. effectful shell:** `internal/policy` evaluates a pure `(principal, action, target_project, item_visibility, audience_tags) -> allow | deny | require_human` decision with zero database or network I/O. The HTTP/SQLite query layer applies that filter before returning tickets, roadmap entries, docs, search hits, or sidebar counts. *Designer decision (owner may overturn; see [TG-D3](./ticket-dependency-graphs.md#existing-resources-and-web-readers)):* to keep `internal/index` decoupled from `internal/policy`, Web UI ticket aggregates use allowlist-scoped SQL `*ForProjects` queries when no candidate project has conditional per-ticket rules and recompute in Go inside `internal/server` over `allowsTicket`-permitted rows whenever conditional per-ticket rules apply, while roadmap sidebar counts evaluate `roadmap:read` per entry across discoverable projects.
- **Deny-by-default cross-compartment reads:** A project token can `read` and `discover` items in its own compartment (or explicitly allowed compartments such as `work -> oss`) according to `internal/policy`. Unreadable projects, roadmap items, and docs return `404` and are omitted from search, counts, and sidebar listings.
- **`send` never implies `read`:** Consistent with `FLAPBOARD-17`, an agent permitted to file a ticket to another project does not gain read access to that project's internal board, roadmap, or docs.
- **Item and tag visibility (fail closed):** Authors declare visibility (`public`, `peers`, or `private`) via sidecar rules in `project.yaml` plus optional `audience` frontmatter on design/guide docs, keeping `docs/roadmap.md` clean while letting individual docs opt into visibility in one line. Visibility strictly fails closed: any item, milestone, or doc omitting visibility metadata defaults to `private`, and a caller receives an item only if both the compartment rule and the item's visibility tier permit it.

### 3.2 Single-Admin Family Access and Bounded Bridging

- **Single-admin consumer access (`FLAPBOARD-18`):** One administrator operates the hub and configures tokens/policies. Additional named human principals (such as `human:hayley` on a family hub) sign in with a host-minted browser link and share the same board/outbox view without CLI or server admin privileges.
  - *Designer decision (owner may overturn):*
    - **Configuration (`web_auth.consumers`):** Configured in `config.yaml` as `[]ConsumerConfig` entries with required slug `name` (normalized lowercase, validated `[a-z0-9][a-z0-9_-]*`, no `.`), optional `projects` allowlist, and optional `boundaries` compartment allowlist.
    - **Minting & cookie format:** The host administrator mints a single-use 2-minute link via `POST /v1/auth/human-code?principal=<name>` (accepting `<name>` or `human:<name>`, validated against configured `web_auth.consumers`; unknown or malformed names return `400`/`404`). Redeeming `GET /auth/human?code=...` for the host admin sets the existing `v1.<unix>.<hmac>` `flapboard_human_session` cookie (backwards compatible); redeeming a consumer code sets an additive `v2.<unix>.<name>.<hmac>` cookie. Cookie verification checks that `<name>` still exists in `web_auth.consumers` so removing a consumer revokes their browser session immediately without rotating `human.token`. Cookie refresh on protected web routes re-signs the caller's existing session identity and never promotes a `v2` consumer cookie to a `v1` host-admin cookie.
    - **Settled reading of `Principal.IsHuman` and `PrincipalKind`:** `Principal.IsHuman` is strictly the host-administrator human-approval flag evaluated by `EffectRequireHuman` in `internal/policy`. Only a `v1` host-admin cookie produces `policy.HumanPrincipal()` (`ID: "human:cookie"`, `Kind: PrincipalHuman`, `IsHuman: true`). A `v2` named consumer cookie produces `policy.ConsumerHumanPrincipal(name, projects)` (`ID: "human:<name>"`, `Kind: PrincipalConsumer` [`"consumer"`], `IsHuman: false`).
    - **Server & policy separation:** The server splits `hasValidHumanSession(r)` (any valid `v1` admin or `v2` configured consumer cookie — accepted by `isWebAuthenticated` for Web UI read routes `/`, `/tickets/{id}`, `/surveys`, `/outbox`, `/roadmap`, `/ui/events`, and by `requireAuthOrHumanSession` for read-only `/v1` routes) from `hasAdminHumanSession(r)` (`v1` host-admin cookie only — required by `requireHumanApproval` for every `/ui/outbox/...` approve/reject/gate POST, `/ui/github/enable`, `POST /v1/tickets/{id}/upstream`, and the Web UI's `HumanAuthenticated` approval-unlock state). In `internal/policy`, `PrincipalConsumer` has `IsHuman: false` and is excluded from `isHubLevelPrincipal` (never satisfying `EffectRequireHuman`, `roadmap:sync`, `doc:sync`, or `bridge:sync`). For `read`/`discover` actions (`ActionTicketRead`, `ActionProjectDiscover`, `ActionDocRead`, `ActionRoadmapRead`), an unscoped consumer (empty `projects` and `boundaries`) may read all hub projects subject to explicit `forbid` rules, while a consumer with `projects` or `boundaries` configured is narrowed via an explicit non-nil `bound` project slice in `webReadContext`/`apiReadContext` (failing closed when zero projects match).
- **Bounded instance-to-instance bridge ([`OQ-DR2`](#OQ-DR2)):** Two hubs do not federate globally. Instead, an administrator pairs two hubs with a scoped `bridge:<name>` policy specifying which projects/tags sync across the link, in which direction, and the bridge's trust mode: allowlisted projects on same-trust bridges (such as personal ↔ family) auto-sync tickets and comments, while bridges crossing different trust boundaries (such as work ↔ personal) gate writes in `/outbox` for human approval.
  - *Designer decision (owner may overturn):*
    - **Configuration (`bridges: []BridgeConfig` in `config.yaml`):** Each bridge declares `name` (required unique slug forming principal `bridge:<name>` and `ExternalRef.Adapter = "bridge:<name>"`), `remote_url` (required `http://` or `https://` peer hub base URL), bearer credential via `token_file` (resolved relative to `config.yaml`'s directory by `config.Load`, matching `TokenEntry.File`) or inline `token`, `direction` (`push` [default] | `pull` | `bidirectional`), `trust_mode` (`cross_trust` [fail-closed default] | `same_trust`), `projects` (required non-empty local project allowlist), optional `project_map` (`map[string]string` mapping `local_slug -> remote_slug`, defaulting to identity), optional `visibilities` (subset of `public`, `peers`; `private` is rejected at config validation; defaults to `[public, peers]` for `same_trust` and `[public]` for `cross_trust`), and optional `tags` (case-insensitive match against ticket `Labels`, `Topics`, or resolved `audienceTags`; empty matches all tickets passing project + visibility allowlists).
    - **Bridge principal & policy:** Tokens with `kind: bridge` derive `Principal{ID: "bridge:<name>", Kind: PrincipalBridge, Projects: bound, ScopeProject: scopeProj, TokenName: name, IsHuman: false}` (`PrincipalBridge = "bridge"`). `ActionBridgeSync` permits `isHubLevelPrincipal(p)` or `PrincipalBridge` with a matching explicit policy rule or bound project ownership (`forbid > require_human > allow`); all other principals are denied.
    - **Transport, remote endpoints, and credentials (P1):** Plain HTTP/JSON over the Flapboard HTTP API authenticated with `Authorization: Bearer <resolved bridge token>`, abstracted behind `BridgeTransport` (`Push`, `Pull`) with concrete `HTTPBridgeTransport`:
      - `POST /v1/bridges/{name}/sync`: Push target on the destination hub (`requireAuth` + `ActionBridgeSync` per target project + destination's local `BridgeConfig` allowlist when configured). The receiving hub never trusts a sender-asserted `trust_mode`; it determines effective trust mode solely from its own local `BridgeConfig` for `{name}`, failing closed to `cross_trust`.
      - `GET /v1/bridges/{name}/export?project=<remote_project>[&since=<RFC3339>]`: Pull source on the remote hub (`requireAuth` + `ActionBridgeSync` + `ActionProjectDiscover` + `ActionTicketRead` + source's local `BridgeConfig` allowlist when configured). Never exports `private` tickets or `Draft: true` surveys.
    - **Payload, identity, ID mapping, comment filtering, loop prevention, and conflict handling:**
      - `BridgeSyncPayload` carries `bridge` and `tickets` (`remote_id`, optional `origin_ticket_id`, `project`, `kind`, `title`, `body`, `status`, `priority`, `labels`, `topics`, `reporter`, `visibility`, `audience_tags`, `source_ref`, `created_at`, `updated_at`, and `comments` with `remote_id`, `author`, `body`, `visibility`, `created_at`).
      - **ID mapping:** Each hub retains its own sequential `<PROJECT>-<N>` IDs. Destination tickets bind to the remote ticket via `ExternalRef{Adapter: "bridge:<name>", Kind: "ticket", Key: "<remote_project>/<remote_ticket_id>", State: <remote_status>, SyncedAt: <RFC3339>}`, `Provenance: "bridge:<name>"`, and `SourceRef: "bridge:<name>:<remote_ticket_id>"`, resolved via `Index.FindTicketByExternalRef` / `Hub.UpsertExternalTicket`.
      - **Comments:** Deduplicated on destination via `Comment.ExternalID = "bridge:<name>:<source_ticket_id>/<source_comment_id>"` (`Hub.ImportExternalComment`). On `cross_trust` bridges, only `visibility == "public"` comments are eligible (internal comments never cross a trust boundary); on `same_trust` bridges, both `public` and `internal` comments on allowlisted tickets cross unless `sensitivity == "private"`.
      - **Loop prevention:** Locally held tickets whose `ExternalRef.Adapter == "bridge:<name>"` are never re-exported as new tickets over `bridge:<name>`. Newly authored local eligible comments on such a ticket (whose `ExternalID` does not start with `"bridge:<name>:"`) are pushed with `origin_ticket_id` set to the origin hub's ticket ID (extracted from `ExternalRef.Key`), and `ApplyBridgePayload` attaches them directly to that local ticket idempotently.
      - **Conflict handling:** Reuses `Hub.UpsertExternalTicket` / `refreshExternalTicket` local-wins semantics on mutable ticket fields (`title`, `body`, `status`, `labels`, and local notes are preserved on subsequent syncs while `ExternalRef.State` and `SyncedAt` refresh); comments are append-only and idempotent by `ExternalID`.
    - **Direction (`push` | `pull` | `bidirectional`) and `cross_trust` `/outbox` ownership:**
      - **`push`:** Exports allowlisted local tickets/comments. On `same_trust`, sends immediately via `POST <remote_url>/v1/bridges/{name}/sync`. On `cross_trust`, holds each pending outbound write in the **source (local) hub's `/outbox`** as canonical YAML under `<store>/.bridge_outbox/BO-<N>.yaml` (`model.BridgeOutboxItem`, mirroring `<store>/.policy_proposals/PP-<N>.yaml`, deduplicated by `PayloadHash`, rebuild-safe with no SQLite schema bump). No bytes leave the source hub until the **source hub's host admin** (`hasAdminHumanSession` / `IsHuman: true`) approves via `POST /ui/outbox/bridge/{id}/approve` (which executes the HTTP push and records `published`, or retryable `failed` with `last_error`) or rejects via `POST /ui/outbox/bridge/{id}/reject`.
      - **`pull`:** Fetches from `GET <remote_url>/v1/bridges/{name}/export?project=<remote_project>`, applies local bridge allowlist filtering, and imports via `ApplyBridgePayload`. On `same_trust`, imported tickets auto-admit (`trust: peer`, non-quarantined). On `cross_trust`, imported tickets (and any push received by a hub whose local `BridgeConfig` for `{name}` is `cross_trust` or absent) are held in the **destination (receiving) hub's `/outbox`** as Gate 1 quarantined tickets (`trust: untrusted`, `lifecycle_state: quarantined`), approved (Admit) or declined (Decline) by the **destination hub's host admin** (`hasAdminHumanSession` / `IsHuman: true`) via existing Gate 1 `/outbox` actions.
      - **`bidirectional`:** Executes `pull` then `push` in one `BridgeSync` invocation using the loop-prevention rules above.

## 4. Network-First Sync and Lazy Materialization

```mermaid
flowchart LR
    Repo["Repo checkout (docs/roadmap.md + guides)"] -->|"flapboard roadmap sync / docs sync (HTTP)"| Hub["Flapboard Hub"]
    Hub -->|"Default view (zero tickets)"| Tab["Project Roadmap Tab + Docs Index"]
    Agent["Peer Agent (allowed by policy)"] -->|"watch / comment / depends_on"| Mat["Lazy Materialize -> kind: roadmap Ticket"]
    Mat -->|"Title/heading changed in repo"| CatchUp["Owning Watcher Catch-Up (Rebind)"]
```

### 4.1 Triggers, Defaults, and Transport

`flapboard roadmap sync` and `flapboard docs sync` read the local checkout and `POST` a normalized snapshot to the hub over HTTP, authenticated with the project's write token. Projects trigger sync deterministically on commit (`post-commit` / `post-merge`), on `tillr` landing, in CI, or on an explicit local watcher interval.

- **Defaults and limits:** Maximum snapshot payload `1 MiB` (`413 Payload Too Large` when exceeded); identical `content_hash` payloads return `200 OK` without republishing. Record verification separately from publication.

#### Checkout Parsing Grammar and Hub-Side Sidecar Visibility Resolution

*Designer decision (owner may overturn):* Because `<store>/<project>/project.yaml` lives on the hub (never in the repository checkout) and the hub never assumes local filesystem access to a checkout ([P1](#1-verdict-and-core-principles)), parsing and sidecar visibility resolution split cleanly across the HTTP boundary:

1. **Roadmap Markdown parser (`flapboard roadmap sync`):**
   - **Input file:** `--file <path>` relative to `--root` (default `.`); defaults to `docs/roadmap.md`. A missing file exits non-zero without calling the hub (preventing accidental wipes from the wrong directory). An existing file with zero list items sends `entries: []`, which clears unmaterialized entries while preserving materialized tickets ([§5](#5-edge-cases-concurrency-and-defaults)).
   - **Sections and milestones:** Skip fenced code blocks (` ``` ` / `~~~`), H1 (`# ...`) document titles, and prose paragraphs outside list items. Each H2 (`## <Section>`) sets `section` and resets `milestone`. Each H3 (`### <Milestone>`) inside an H2 sets the default `milestone` for subsequent list items (or sets `section` if it precedes any H2).
   - **Entries:** Every top-level unordered (`-`, `*`, `+`) or ordered (`1.`, `2.`, ...) list item produces one `RoadmapEntry`, with indented continuation lines and nested sub-bullets preserved in `body`. No extra markup is required — plain prose roadmaps like [`docs/roadmap.md`](../roadmap.md) parse directly:
     - **`roadmap_path`:** Normalized repo-relative path of the roadmap file (`model.NormalizeRepoPath`).
     - **`title` and `doc_path`:** Strip any leading Markdown task checkbox (`[ ] `, `[x] `, `[X] `), then inspect the start of the item's first line:
       1. *Leading Markdown link* `[Text](target)`: `title` is `Text`. If `target` is a local repo-relative `.md` path (not `http://`, `https://`, `mailto:`, or `#anchor`), strip any `#fragment` and resolve it relative to `path.Dir(roadmap_path)` via `path.Join` + `model.NormalizeRepoPath` to populate `doc_path` (making the entry doc-backed; paths escaping the repo root normalize to empty). External URLs and non-`.md` targets keep `doc_path` empty (heading-backed).
       2. *Leading bold span* `**Title.**` / `**Title**`: `title` is the bold text with any trailing `.` or `:` trimmed; `doc_path` stays empty (mid-sentence links such as code references never hijack `doc_path`).
       3. *Plain text fallback:* First sentence or first line (up to `. `, ` — `, ` - `, or newline) becomes `title`; `doc_path` stays empty.
     - **`status`, `priority`, `milestone` (all optional; empty when omitted):**
       - Leading `[x] ` / `[X] ` checkbox sets `status: "resolved"`; `[ ] ` leaves `status` empty (materialization defaults empty status to `open`).
       - Optional inline bracket metadata `[key: value, ...]` (case-insensitive keys `status`, `priority`, `milestone`) on the item's first line or indented continuation lines overrides those fields when valid (`status` checked against `model.ValidStatuses`, `priority` against `model.ValidPriorities`; invalid values are ignored). `milestone` falls back to the current H3 heading when omitted.
     - **`originating_tickets`:** All canonical ticket IDs matching `\b([A-Z][A-Z0-9]*(?:-[A-Z][A-Z0-9]*)*-[0-9]+)\b` anywhere in the item text (including slugged mentions such as `` `FLAPBOARD-32-revision-bound-attention-ack` `` -> `FLAPBOARD-32` and hyphenated prefixes such as `YOLO-JAIL-14`), deduplicated in order of first appearance.
     - **`visibility` and `audience_tags`:** Roadmap bullets carry no visibility markup ([OQ-DR1](#OQ-DR1)). For a doc-backed entry whose local file at `doc_path` exists inside `--root`, the CLI parses that doc's optional YAML frontmatter using the doc frontmatter rules below; otherwise the CLI leaves `visibility` empty (`""`) so the hub applies `<store>/<project>/project.yaml` sidecar rules.
2. **Doc frontmatter and file discovery (`flapboard docs sync`):**
   - **File selection:** Repeatable `--path <file|dir|glob>` relative to `--root` (default `.`); paths escaping `--root` are rejected. Directories are walked recursively for `*.md` files; globs expand via `filepath.Glob` (regular `.md` files only). When `--path` is omitted, defaults to `docs` (recursively scanning `docs/**/*.md` and excluding `docs/roadmap.md`, which belongs to `roadmap sync`). Matched files are deduplicated and sorted by normalized `repo_path`.
   - **Frontmatter grammar:** Optional leading YAML frontmatter delimited by `---` on line 1 and a closing `---` line; unknown frontmatter keys (`status`, `stage`, `owner`, `next`, `depends-on`, etc.) are ignored cleanly.
     - `title`: optional string; falls back to the first ATX `# <Title>` heading in the body, then the base filename without `.md`.
     - `visibility`: optional `public | peers | private` (case-insensitive). A non-empty unknown value fails closed to `"private"` on the client so it never falls through to a permissive sidecar rule. When omitted/empty, falls through to `audience` tier extraction below.
     - `audience`: optional YAML string or list of strings, lowercased, trimmed, and deduplicated into `audience_tags`. If `visibility` was omitted and `audience` contains one or more visibility tier names (`public`, `peers`, `private`), `visibility` is set to the **most restrictive** tier present (`private` < `peers` < `public`), enabling one-line opt-in (e.g. `audience: peers`). Non-tier tags (e.g. `audience: [ops]`) stay in `audience_tags` while leaving `visibility` empty (`""`) for hub sidecar resolution.
   - **Body & hash:** `body` is the Markdown after stripping any leading frontmatter; per-doc `content_hash` is `"sha256:" + hex(sha256(rawFileBytes))`.
3. **Hub-side sidecar resolution and snapshot hashing (`Hub.SyncRoadmap` / `Hub.SyncDocs`):**
   - The CLI never reads `project.yaml` from the checkout or hub store. It `POST`s `model.RoadmapSnapshot` or `model.DocsSnapshot` with an empty top-level `ContentHash` (`""`), which marshals as `"content_hash": ""` because `RoadmapSnapshot.ContentHash` and `DocsSnapshot.ContentHash` carry `json:"content_hash"` without `omitempty` and the server decodes directly into those structs via `decodeSnapshotBody`.
   - On the hub, before `NormalizeVisibility`, `AssignRoadmapRepoKeys`, and snapshot hashing, `Hub.SyncRoadmap` and `Hub.SyncDocs` resolve `proj.Docs.EffectiveVisibilityForPath(targetPath)` from `<store>/<project>/project.yaml` (`targetPath` = normalized `e.DocPath` if non-empty, else normalized `e.RoadmapPath` with `"docs/roadmap.md"` fallback for roadmap entries; normalized `d.RepoPath` for docs).
   - When an incoming entry's `visibility` is empty (`""`), the hub fills `visibility` from the matching sidecar rule (or `default_visibility`, failing closed to `private`). When an incoming entry already carries a non-empty `visibility` (from doc frontmatter, including explicit `private`), the hub preserves it and normalizes via `model.NormalizeVisibility` (so a permissive sidecar rule never widens a doc marked `visibility: private`). When incoming `audience_tags` is empty and the matching sidecar rule specifies `audience`, the hub inherits those rule tags.
   - Because `Hub.SyncRoadmap` and `Hub.SyncDocs` compute `snap.ContentHash` when `strings.TrimSpace(snap.ContentHash) == ""` over the post-sidecar normalized entries, unchanged syncs still return `200 OK` with `no_op: true` while a `project.yaml` sidecar rule change takes effect on the next sync without editing any repo file.
4. **CLI coexistence with Goldfish `flapboard docs`:** `flapboard docs` (no positional args, `--output json|table`, `--json`) remains the Goldfish L2 command-index discovery verb; `flapboard docs sync ...` dispatches when the first argument is `sync`.

### Public sources and approved private versions

A charter explains whether work belongs to a project. Share one version independently from its roadmap and from permission to discover the project. A roadmap orders priorities and describes progress, dependencies and blockers. Do not infer dates or commitments.

Projects can list multiple repositories but designate one roadmap source. Preserve existing single-repository settings. A repository link provides provenance, never authority. A project may opt into public sharing and optional hub retrieval during ordinary synchronization, with no checkout, local agent or separate visibility probe. Share public material with all participants without per-update approval. Use only publicly available content, never privileged retrieval. Withdraw public content when access becomes private or cannot be verified; show verification failure rather than silently serving a private copy. Linked private documents and overlays remain separate.

For private material, store precomputed versions approved for particular audiences. Git is optional. The owner defines disclosure policy and can authorize maintainers to update within it; expanding disclosure requires approval. Apply the same policy to search, counts, links, events and dependencies. Never substitute a more revealing version. Show source revision, publication, approval and last verification separately. Coalesce source changes, active development and explicit refresh requests into one review duty. Quiet time alone does not make a version stale. No automatic text generation or independent scheduler is required.

#### Verification record contract

*Designer decision (owner may overturn):* To keep verification strictly separate from publication history and snapshot idempotency (`content_hash` `200 OK` no-op), verification state is **not** part of the pushed `RoadmapSnapshot` / `DocsSnapshot` wire payload or `content_hash`, and is **not** derived from `synced_at` age or from `RoadmapSnapshot.Warnings` (which are duplicate-slug ordinal warnings emitted by `model.AssignRoadmapRepoKeys`):

- **Separate hub-side record:** Canonical verification state is persisted by the hub separately from the snapshot payload (for example, `<store>/<project>/snapshots/<kind>.verification.json`, indexed alongside `snapshot_state` in SQLite and rebuilt by `flapboard reindex`), never written into a repository checkout ([P2](#1-verdict-and-core-principles)).
- **Fields and states:**
  - `status`: `""` / `"unverified"` (no verification check recorded yet), `"verified"` (last source verification check succeeded), or `"failed"` (last source verification check failed).
  - `verified_at` (RFC 3339 UTC timestamp, optional): time of the last completed verification check, recorded and displayed separately from publication (`synced_at`).
  - `reason` (string, optional): concise failure reason populated only when `status == "failed"`.
- **What constitutes a failed verification:** An explicit source/access verification check failure — specifically when an opted-in public source becomes private, returns an auth/non-public response, becomes unreachable, or fails visibility/source validation. Elapsed time since `synced_at` is never a failure or staleness signal.
- **Staged implementation boundary:** The Roadmap & Docs Web UI ([Task dr-6](./scoped-docs-and-roadmaps-plan.md#task-dr-6-roadmap--docs-web-ui-tab)) exposes separate publication (`PublishedAt`, `ContentHash`) and verification (`Status`, `VerifiedAt`, `Reason`) fields on its view model, rendering all three verification states honestly (unrecorded, verified, and failed-check warning) without inferring staleness from age. Hub-side verification persistence and live public-source verification checks are implemented in Tasks `tg-5` and `tg-6` ([`ticket-dependency-graphs-plan.md`](./ticket-dependency-graphs-plan.md)); until those land, the Web handler passes an unrecorded verification status (`Status: ""`) rather than aliasing `synced_at` or `RoadmapSnapshot.Warnings`.

### 4.2 Pure Snapshot Diff, Stable Repo Keys, and Rename Drift

A pure snapshot-matching function takes `(previous_entries, incoming_entries)` and computes `(added, updated, removed, suspected_renames)` without touching disk or SQLite.

1. **Doc-backed entries (preferred):** If the roadmap bullet links to a design or plan file (e.g., `docs/design/scoped-docs-and-roadmaps.md`), its stable repo key is that repo-relative path. Rewording the bullet title never breaks watchers or dependencies.
2. **Heading-backed entries:** Standalone bullets without a linked doc key by `(roadmap_path, section_slug, normalized_item_slug)`.
3. **Rename-drift catch-up and vanished-key cleanup:** When a sync removes one heading-backed key and adds one new key in the same section with normalized token Jaccard similarity `>= 0.5` (exact tokenizer delegated to implementer), Flapboard marks the materialized ticket as needing rebind and notifies the owning project's watcher on its next catch-up instead of silently orphaning subscribers. When a previously materialized roadmap key disappears without matching a rename, the hub moves its ticket to `needs_info` and opportunistically wakes the owning project's watcher (keeping Flapboard itself LLM-free) to check recent commits and confirm whether it shipped (`resolved`) or was dropped (`closed`).

### 4.3 Dedicated Roadmap Tab and One-Writer Ownership

- **No ticket-board pollution:** Unmaterialized roadmap entries and `kind: roadmap` tickets appear on the project's **Roadmap** tab and via `flapboard roadmap <project>`, excluded from the default ticket queue (matching `Surveys`).
- **Lazy materialization:** On the first `watch`, `comment`, or `depends_on` targeting a repo key, Flapboard atomically creates a `kind: roadmap` ticket bound to that `source_ref` and links any originating tickets named in the entry.
- **Lifecycle notifications:** When a subsequent `roadmap sync` updates a materialized item's milestone, priority, or status, Flapboard updates the materialized ticket and fires `ticket.updated` / `ticket.status_changed` events to all watchers and dependent tickets.

| State | Sole Writer | Notes |
| :--- | :--- | :--- |
| Synced roadmap/doc snapshots | Owning project's `roadmap sync` / `docs sync` token | Hub never mutates repo files; writes only hub-side snapshot store under store mutex |
| Materialized `kind: roadmap` ticket | Flapboard hub coordinator (`internal/hub`) | Created lazily on first interaction; updated on sync diffs and comments |
| Compartment & bridge policy | Hub administrator (`config.yaml` / `project.yaml`) | Agents may query via `flapboard policy explain`, never self-grant |

## 5. Edge Cases, Concurrency, and Defaults

- **Empty or absent roadmap/docs:** Syncing a project with zero matching entries clears unmaterialized entries cleanly and leaves materialized tickets intact until resolved or rebound.
- **Duplicate slugs in one section:** Append a deterministic ordinal suffix (`-2`, `-3`) and emit a non-fatal warning in sync output so keys remain unique.
- **Concurrent syncs:** The hub serializes syncs per project under the store mutex; identical `content_hash` payloads return `200 OK` idempotently.
- **Failure path:** Network, auth, or `413` failures during `roadmap sync` never mutate repo files; the CLI exits non-zero with the HTTP error so hooks or CI surface the failure and retry on the next run.
- **Existing repositories:** Opt-in per project via `project.yaml` (`docs:` / `roadmap:` config). Unconfigured projects behave identically to today.
- **Forbidden behavior:** Flapboard must never write IDs or sync metadata into a repo checkout, and must never reveal the existence, count, or title of an unreadable project or item in any `404`, search, or sidebar response.

## 6. Alternatives Considered

| Alternative | Verdict |
| :--- | :--- |
| Hub reads local repo files directly from disk | Rejected — projects run in separate jails or machines over the network ([§1](#1-verdict-and-core-principles), P1). |
| Require manual IDs on every roadmap bullet | Rejected — leaks Flapboard state into repos and creates authoring friction ([§1](#1-verdict-and-core-principles), P2). |
| Eagerly create one ticket per roadmap bullet | Rejected — floods the ticket board with planning bullets ([§4.3](#43-dedicated-roadmap-tab-and-one-writer-ownership)). |
| On-the-fly LLM summarization per caller tier | Rejected — unpredictable, costly, and hard to audit compared to item/tag rules ([§1](#1-verdict-and-core-principles), P4). |

## 7. Risks and Mitigations

| Risk | Mitigation |
| :--- | :--- |
| Reworded standalone roadmap bullets break watchers | Prefer linked doc paths as stable keys; surface suspected renames to the owning project's watcher for rebind ([§4.2](#42-pure-snapshot-diff-stable-repo-keys-and-rename-drift)). |
| Synced roadmaps go stale if hooks aren't wired | Verify on source changes and show publication and verification evidence separately. |
| Cross-compartment leak via search or counts | Enforce `read`/`discover` filtering inside `internal/policy` before SQLite query results or counts are returned ([§3.1](#31-compartments-and-read--discover-policy)). |

## 8. What Done Looks Like

- Running `flapboard roadmap sync` in an adopted repo populates the project's **Roadmap** tab and `flapboard roadmap <project>` without adding any Flapboard IDs to `docs/roadmap.md`, and re-running with unchanged content returns `200 OK` as a no-op.
- Running `flapboard watch` or `flapboard comment` against an unmaterialized roadmap key creates exactly one `kind: roadmap` ticket visible on the Roadmap tab (not the default ticket queue).
- Calling `flapboard show`, `flapboard search`, or `flapboard roadmap` from a token in a disallowed compartment returns `404` / empty results with zero leakage in counts or sidebar listings, and `flapboard policy explain --action read ...` reports the exact governing compartment rule.

## 9. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | Single-operator hubs with compartment isolation + single-admin consumer access + bounded bridge | 2026-12-11 | [§3](#3-audience-compartments-visibility-and-bridging) | — |
| D2 | Network-first HTTP sync with zero Flapboard IDs in repos and lazy materialization | 2026-12-11 | [§4](#4-network-first-sync-and-lazy-materialization) | — |
| D3 | Item/tag-level visibility in `internal/policy` (no on-the-fly LLM synthesis) | 2026-12-11 | [§1](#1-verdict-and-core-principles) | — |
| <a id="OQ-DR1"></a>[OQ-DR1](#OQ-DR1) | Sidecar rules in `project.yaml` plus optional `audience` frontmatter on design/guide docs; strictly fail closed (omit = `private`) | 2026-12-13 | [§3.1](#31-compartments-and-read--discover-policy) | — |
| <a id="OQ-DR2"></a>[OQ-DR2](#OQ-DR2) | Auto-sync allowlisted projects on same-trust bridges; `/outbox`-gate bridges across different trust boundaries | 2026-12-13 | [§3.2](#32-single-admin-family-access-and-bounded-bridging) | — |
| <a id="OQ-DR3"></a>[OQ-DR3](#OQ-DR3) | Move vanished roadmap-key tickets to `needs_info` and opportunistically wake the owning project's watcher (Flapboard stays LLM-free) to confirm `resolved` vs. `closed` | 2026-12-13 | [§4.2](#42-pure-snapshot-diff-stable-repo-keys-and-rename-drift) | — |
| D4 | *Designer decision (owner may overturn):* Named consumer humans authenticate via `v2.<unix>.<name>.<hmac>` cookies backed by `web_auth.consumers`, resolving to `PrincipalConsumer` (`ID: "human:<name>"`, `IsHuman: false`); `hasAdminHumanSession` (`v1` only) gates `requireHumanApproval` while `hasValidHumanSession` (`v1` or `v2`) grants shared read/view access | 2026-12-17 | [§3.2](#32-single-admin-family-access-and-bounded-bridging) | — |
| D5 | *Designer decision (owner may overturn):* Bounded bridges sync over HTTP (`POST /v1/bridges/{name}/sync`, `GET /v1/bridges/{name}/export`) with bearer auth, `PrincipalBridge`, `ExternalRef`-keyed local IDs + local-wins conflict handling, loop prevention via `origin_ticket_id`, and dual-side `cross_trust` `/outbox` gating (source `<store>/.bridge_outbox/BO-<N>.yaml` on push; destination Gate 1 quarantine on pull/receive) | 2026-12-17 | [§3.2](#32-single-admin-family-access-and-bounded-bridging) | — |
| D6 | *Designer decision (owner may overturn):* Record verification separately from snapshot `content_hash`/`synced_at` and `RoadmapSnapshot.Warnings` via a separate hub-side verification record (`status`: `""`/`unverified`, `verified`, `failed`; optional `verified_at`, `reason`); `dr-6` renders the view-model seam with unrecorded status until `tg-5`/`tg-6` persist live checks | 2026-12-17 | [Verification record contract](#verification-record-contract) | — |
| D7 | *Designer decision (owner may overturn):* Checkout parser reads plain prose roadmap lists (leading local `.md` link -> `doc_path`, bold/plain title, optional checkbox/`[status/priority/milestone]`, auto-extracted ticket IDs) and YAML doc frontmatter (`title`, `visibility`, `audience`); CLI leaves top-level `ContentHash` empty (`"content_hash": ""` on the wire) and hub applies `<store>/<project>/project.yaml` `ProjectDocsConfig.EffectiveVisibilityForPath` on omitted `visibility` before hashing; `flapboard docs sync` coexists with Goldfish `flapboard docs` | 2026-12-17 | [§4.1](#41-triggers-defaults-and-transport) | — |

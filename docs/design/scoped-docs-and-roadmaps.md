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

- **Pure decision vs. effectful shell:** `internal/policy` evaluates a pure `(principal, action, target_project, item_visibility, audience_tags) -> allow | deny | require_human` decision with zero database or network I/O. The HTTP/SQLite query layer applies that filter before returning tickets, roadmap entries, docs, search hits, or sidebar counts.
- **Deny-by-default cross-compartment reads:** A project token can `read` and `discover` items in its own compartment (or explicitly allowed compartments such as `work -> oss`) according to `internal/policy`. Unreadable projects, roadmap items, and docs return `404` and are omitted from search, counts, and sidebar listings.
- **`send` never implies `read`:** Consistent with `FLAPBOARD-17`, an agent permitted to file a ticket to another project does not gain read access to that project's internal board, roadmap, or docs.
- **Item and tag visibility (fail closed):** Authors declare visibility (`public`, `peers`, or `private`) via sidecar rules in `project.yaml` plus optional `audience` frontmatter on design/guide docs, keeping `docs/roadmap.md` clean while letting individual docs opt into visibility in one line. Visibility strictly fails closed: any item, milestone, or doc omitting visibility metadata defaults to `private`, and a caller receives an item only if both the compartment rule and the item's visibility tier permit it.

### 3.2 Single-Admin Family Access and Bounded Bridging

- **Single-admin consumer access (`FLAPBOARD-18`):** One administrator operates the hub and configures tokens/policies. Additional named human principals (such as `human:hayley` on a family hub) sign in with a host-minted browser link and share the same board/outbox view without CLI or server admin privileges.
- **Bounded instance-to-instance bridge:** Two hubs do not federate globally. Instead, an administrator pairs two hubs with a scoped `bridge:<name>` policy specifying which projects/tags sync across the link, in which direction, and the bridge's trust mode: allowlisted projects on same-trust bridges (such as personal ↔ family) auto-sync tickets and comments, while bridges crossing different trust boundaries (such as work ↔ personal) gate writes in `/outbox` for human approval.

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

### Public sources and approved private versions

A charter explains whether work belongs to a project. Share one version independently from its roadmap and from permission to discover the project. A roadmap orders priorities and describes progress, dependencies and blockers. Do not infer dates or commitments.

Projects can list multiple repositories but designate one roadmap source. Preserve existing single-repository settings. A repository link provides provenance, never authority. A project may opt into public sharing and optional hub retrieval during ordinary synchronization, with no checkout, local agent or separate visibility probe. Share public material with all participants without per-update approval. Use only publicly available content, never privileged retrieval. Withdraw public content when access becomes private or cannot be verified; show verification failure rather than silently serving a private copy. Linked private documents and overlays remain separate.

For private material, store precomputed versions approved for particular audiences. Git is optional. The owner defines disclosure policy and can authorize maintainers to update within it; expanding disclosure requires approval. Apply the same policy to search, counts, links, events and dependencies. Never substitute a more revealing version. Show source revision, publication, approval and last verification separately. Coalesce source changes, active development and explicit refresh requests into one review duty. Quiet time alone does not make a version stale. No automatic text generation or independent scheduler is required.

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

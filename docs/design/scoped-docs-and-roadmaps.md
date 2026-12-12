---
status: in-review
stage: DESIGN
next: "Rule OQ-DR1, OQ-DR2, and OQ-DR3 to settle doc visibility metadata, instance bridging, and deleted-item cleanup"
---

# Scoped Docs, Network-Synced Roadmaps, and Compartments

**Status:** 2026-12-11. Nothing built. Grounded at `b145747`.

> **In short.** Adopted projects push roadmaps and registered docs over HTTP into Flapboard, where a dedicated Roadmap tab and item/tag-level policy compartments let peer agents watch, comment on, and depend on roadmap items without writing Flapboard IDs into any repository.

**Why it matters.** Agents today cannot discover another project's priorities, user guides, or plans without either sharing raw filesystem access or risking confidential work leaking across OSS, personal, family, and corporate boundaries.

**The shape.** Network-first `roadmap sync` and `docs sync` push repo-keyed entries into Flapboard's store, **lazy materialization** promotes an item to a trackable ticket only on first interaction, and `internal/policy` filters visibility by compartment and tag.

**Cost.** Adds a `kind: roadmap` lifecycle, read/discover policy actions, and a bounded instance-to-instance bridge seam; requires projects to run a sync hook or watcher to stay current.

**Start at [§4](#4-network-first-sync-and-lazy-materialization)** — lazy materialization and repo-native keys.

**Needs your ruling:** [OQ-DR1](#OQ-DR1), [OQ-DR2](#OQ-DR2), [OQ-DR3](#OQ-DR3).

**Reads with:** [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (the policy engine this extends), [`github-pr-lifecycle.md`](./github-pr-lifecycle.md) (sibling design sharing the same boundary model), [`../roadmap.md`](../roadmap.md) (priority and sequencing).

---

## 1. Verdict and Core Principles

Each Flapboard hub is **single-operator** (for example, a personal hub, a work hub, or a single-admin family hub), not an open multi-tenant server. Cross-project discovery and cross-instance sharing rest on five principles:

- **P1. Network-first sync over HTTP.** Projects may run on different machines or jails from the Flapboard hub. Syncing roadmaps and docs always happens over Flapboard's HTTP API (`flapboard roadmap sync`, `flapboard docs sync`); the hub never assumes local filesystem access to a project's checkout.
- **P2. Zero Flapboard IDs in tracked repositories.** Repositories own their Markdown (`docs/roadmap.md`, `docs/guides/`, `docs/design/`). Flapboard never writes ticket IDs, annotations, or sync markers back into any repo.
- **P3. Lazy materialization.** Synced roadmap items live on a dedicated per-project **Roadmap** tab without creating ticket-board clutter. An item materializes into a `kind: roadmap` ticket only the first time an agent or human watches, comments on, or declares `depends_on` against it.
- **P4. Deterministic item/tag-level visibility.** Access control uses explicit compartment boundaries and item/tag visibility labels evaluated by `internal/policy` — never on-the-fly LLM redaction or summarization.
- **P5. Bounded instance-to-instance bridging.** Separate hubs (such as personal ↔ family, or selective personal ↔ work OSS) connect through an explicit, policy-governed bridge rather than open federation.

## 2. Current State and Gap

Flapboard already enforces `X-Scope-Project` isolation on scoped tokens, evaluates `forbid > require_human > allow` in `internal/policy` ([`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md)), and keeps non-ticket workflows (`Surveys`) cleanly separated from the default ticket board.

Three gaps block cross-project planning today:

1. **No read or discover policy actions:** `internal/policy` governs `file` (write) and external gates, not `read` or `discover` across compartments (`oss`, `personal`, `family`, `work`), as noted in [`../roadmap.md`](../roadmap.md) (`FLAPBOARD-17`).
2. **No roadmap or doc registry:** Projects have no way to push their `docs/roadmap.md` or user guides into Flapboard so another project's agent can inspect priorities or ask questions without opening the repo.
3. **No single-admin consumer or bridge model:** A family hub needs non-admin human access (e.g., a second named human principal sharing the same view without server administration), and separate hubs need a limited sync bridge.

## 3. Audience Compartments, Visibility, and Bridging

### 3.1 Compartments and `read` / `discover` Policy

Every adopted project belongs to a **compartment** (also called a `boundary`): `oss`, `personal`, `family`, or `work` (extensible per hub).

- **Deny-by-default cross-compartment reads:** A project's token can read and discover items in its own compartment (or explicitly allowed compartments such as `work -> oss`) according to `internal/policy` rules. Unreadable projects, roadmap items, and docs return `404` and are omitted from search, counts, and sidebar listings.
- **`send` never implies `read`:** Consistent with `FLAPBOARD-17`, an agent permitted to file a ticket to another project does not gain read access to that project's internal board, roadmap, or docs.
- **Item and tag visibility:** Each roadmap item, milestone, or registered doc carries an explicit visibility tier (`public`, `peers`, or `private`) and optional audience tags. A caller receives an item only if both the project compartment rule and the item's visibility tier allow it.

### 3.2 Single-Admin Family Access and Bounded Bridging

- **Single-admin consumer access (`FLAPBOARD-18`):** One administrator operates the hub and configures tokens/policies. Additional named human principals (such as `human:hayley` on a family hub) sign in with a host-minted browser link and share the same board/outbox view without needing CLI or server admin access.
- **Bounded instance-to-instance bridge:** Two hubs do not federate globally. Instead, an administrator pairs two hubs with a scoped `bridge:<name>` policy specifying which projects/tags sync across the link, in which direction, and whether cross-bridge items require `/outbox` approval before crossing.

## 4. Network-First Sync and Lazy Materialization

```mermaid
flowchart LR
    Repo["Repo checkout (docs/roadmap.md + guides)"] -->|"flapboard roadmap sync / docs sync (HTTP)"| Hub["Flapboard Hub"]
    Hub -->|"Default view (zero tickets)"| Tab["Project Roadmap Tab + Docs Index"]
    Agent["Peer Agent (allowed by policy)"] -->|"watch / comment / depends_on"| Mat["Lazy Materialize -> kind: roadmap Ticket"]
    Mat -->|"Title/heading changed in repo"| CatchUp["Owning Watcher Catch-Up (Rebind)"]
```

### 4.1 Triggers and Transport

`flapboard roadmap sync` and `flapboard docs sync` read the local checkout and `POST` a normalized snapshot to the hub over HTTP, authenticated with the project's write token. Projects trigger sync mechanically on commit (`post-commit` / `post-merge`), on `tillr` landing, in CI, or via a lightweight file watcher. Each payload includes a `content_hash` so unchanged syncs are no-ops.

### 4.2 Stable Repo-Native Keys and Rename Drift

Every synced roadmap entry gets a deterministic **repo key** (`source_ref`) without adding IDs to Markdown:

1. **Doc-backed entries (preferred):** If the roadmap bullet links to a design or plan file (e.g., `docs/design/scoped-docs-and-roadmaps.md`), its stable key is that repo-relative path. Rewording the bullet title never breaks watchers or dependencies.
2. **Heading-backed entries:** Standalone bullets without a linked doc key by `(roadmap_path, section_slug, normalized_item_slug)`.
3. **Rename-drift catch-up:** If a sync sees one key vanish and one new key appear in the same section with similar text, Flapboard marks the materialized ticket as needing rebind and notifies the owning project's watcher on its next catch-up instead of silently orphaning subscribers.

### 4.3 Dedicated Roadmap Tab and Ticket Duality

- **No ticket-board pollution:** Unmaterialized roadmap entries and `kind: roadmap` tickets appear on the project's **Roadmap** tab and via `flapboard roadmap <project>`, excluded from the default ticket queue (the same pattern used for `Surveys`).
- **Lazy materialization:** On the first `watch`, `comment`, or `depends_on` targeting a repo key, Flapboard atomically creates a `kind: roadmap` ticket bound to that `source_ref` and links any originating tickets named in the entry.
- **Lifecycle notifications:** When a subsequent `roadmap sync` marks the entry shipped or removed (or updates its milestone/priority), Flapboard updates the materialized ticket and fires standard `ticket.updated` / `ticket.status_changed` events to all watchers and dependent tickets.

## 5. Edge Cases, Concurrency, and Defaults

- **Empty or absent roadmap/docs:** Syncing a project with zero matching entries clears unmaterialized entries cleanly and leaves materialized tickets intact until resolved or rebound.
- **Duplicate slugs in one section:** Append a deterministic ordinal suffix (`-2`, `-3`) and emit a non-fatal warning in sync output so keys remain unique.
- **Concurrent syncs:** The hub serializes syncs per project under the store mutex; identical `content_hash` payloads return `200 OK` idempotently.
- **Failure path:** Network or auth failures during `roadmap sync` never mutate repo files; the caller logs the error and retries on the next hook/timer tick.
- **Existing repositories:** Opt-in per project via `project.yaml` (`docs:` / `roadmap:` config). Unconfigured projects behave identically to today.
- **Forbidden behavior:** Flapboard must never write IDs or sync metadata into a repo checkout, and must never reveal the existence, count, or title of an unreadable project or item in any `404`, search, or sidebar response.

## 6. Alternatives Considered

| Alternative | Verdict |
| :--- | :--- |
| Hub reads local repo files directly from disk | Rejected — projects run in separate jails or machines over the network ([§1](#1-verdict-and-core-principles), P1). |
| Require manual IDs on every roadmap bullet | Rejected — leaks Flapboard state into repos and creates authoring friction ([§1](#1-verdict-and-core-principles), P2). |
| Eagerly create one ticket per roadmap bullet | Rejected — floods the ticket board with planning bullets ([§4.3](#43-dedicated-roadmap-tab-and-ticket-duality)). |
| On-the-fly LLM summarization per caller tier | Rejected — unpredictable, costly, and hard to audit compared to item/tag rules ([§1](#1-verdict-and-core-principles), P4). |

## 7. Risks and Mitigations

| Risk | Mitigation |
| :--- | :--- |
| Reworded standalone roadmap bullets break watchers | Prefer linked doc paths as stable keys; surface suspected renames to the owning project's watcher for rebind ([§4.2](#42-stable-repo-native-keys-and-rename-drift)). |
| Synced roadmaps go stale if hooks aren't wired | Trigger `roadmap sync` in `tillr` post-land hooks / CI, and record `synced_at` age in the Roadmap UI. |
| Cross-compartment leak via search or counts | Enforce `read`/`discover` filtering inside `internal/policy` before SQLite query results or counts are returned ([§3.1](#31-compartments-and-read--discover-policy)). |

## 8. Open Questions and Decision Ledger

### Open Questions

1. 💬 **OQ-DR1: Where should visibility tags for roadmap items and registered docs live?**

   <!-- vantage: question id=OQ-DR1 leaning="Sidecar manifest in project.yaml or .flapboard.yaml for external/roadmap rules, with optional frontmatter audience tag on individual design/guide docs." -->

   _Leaning:_ Sidecar manifest in `project.yaml` or `.flapboard.yaml` for external/roadmap rules, with optional frontmatter `audience` tag on individual design/guide docs.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-DR2: For a bounded instance-to-instance bridge (e.g., personal ↔ family), what default sync and approval mode should apply?**

   <!-- vantage: question id=OQ-DR2 leaning="Explicit per-project allowlist with bidirectional ticket/comment sync for paired family boards, and human /outbox gate when bridging across different trust boundaries." -->

   _Leaning:_ Explicit per-project allowlist with bidirectional ticket/comment sync for paired family boards, and human `/outbox` gate when bridging across different trust boundaries.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-DR3: When a lazily materialized roadmap item is deleted (not renamed) from `docs/roadmap.md`, what happens to its ticket?**

   <!-- vantage: question id=OQ-DR3 leaning="Move to needs_info and notify the owning project's watcher so an agent confirms whether it shipped (resolved) or was dropped (closed)." -->

   _Leaning:_ Move to `needs_info` and notify the owning project's watcher so an agent confirms whether it shipped (`resolved`) or was dropped (`closed`).

   **Answer:**
   > _(empty — fill in when decided)_

### Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | Single-operator hubs with compartment isolation + single-admin consumer access + bounded bridge | 2026-12-11 | [§3](#3-audience-compartments-visibility-and-bridging) | — |
| D2 | Network-first HTTP sync with zero Flapboard IDs in repos and lazy materialization | 2026-12-11 | [§4](#4-network-first-sync-and-lazy-materialization) | — |
| D3 | Item/tag-level visibility in `internal/policy` (no on-the-fly LLM synthesis) | 2026-12-11 | [§1](#1-verdict-and-core-principles) | — |

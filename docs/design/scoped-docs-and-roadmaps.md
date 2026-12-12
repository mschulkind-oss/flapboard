---
status: in-review
stage: DESIGN
next: "Rule OQ-DR1, OQ-DR2, and OQ-DR3 to settle visibility metadata, instance bridging, and deleted-item cleanup"
---

# How projects share roadmaps and docs across boundaries without leaking secrets or repo IDs

**Status:** 2026-12-11. Nothing built. Grounded at `b145747`.

> **In short.** Projects push their roadmaps and registered docs over HTTP into Flapboard, where a dedicated Roadmap tab and deterministic compartment rules let peer agents watch, comment on, and depend on milestones without writing Flapboard IDs into any repository.

**Why it matters.** Agents today cannot discover another project's priorities, plans, or guides without either sharing raw filesystem access or risking confidential work leaking across OSS, personal, family, and corporate boundaries.

**The shape.** Network-first `roadmap sync` and `docs sync` push repo-keyed snapshots into Flapboard, lazy materialization promotes an item to a trackable ticket only on first interaction, and `internal/policy` gates every read and discover query by compartment and visibility.

**Cost.** Adds a `kind: roadmap` lifecycle, `read`/`discover` policy actions, and a bounded instance-to-instance bridge seam; requires projects to trigger sync on commit, landing, or timer to stay current.

**Start at [§4](#4-network-first-sync-and-lazy-materialization)** — network-first sync, repo-native keys, and lazy materialization.

**Needs your ruling:** [OQ-DR1](#OQ-DR1), [OQ-DR2](#OQ-DR2), [OQ-DR3](#OQ-DR3).

**Reads with:** [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (the policy engine this extends), [`github-pr-lifecycle.md`](./github-pr-lifecycle.md) (sibling design sharing the boundary model), [`../roadmap.md`](../roadmap.md) (priority and sequencing).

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
- **Item and tag visibility:** Each roadmap item, milestone, or registered doc carries an explicit visibility tier (`public`, `peers`, or `private`; default `private` when omitted) and optional `audience` tags. A caller receives an item only if both the compartment rule and the item's visibility tier permit it.

### 3.2 Single-Admin Family Access and Bounded Bridging

- **Single-admin consumer access (`FLAPBOARD-18`):** One administrator operates the hub and configures tokens/policies. Additional named human principals (such as `human:hayley` on a family hub) sign in with a host-minted browser link and share the same board/outbox view without CLI or server admin privileges.
- **Bounded instance-to-instance bridge:** Two hubs do not federate globally. Instead, an administrator pairs two hubs with a scoped `bridge:<name>` policy specifying which projects/tags sync across the link, in which direction, and whether cross-bridge items require `/outbox` approval before crossing ([OQ-DR2](#OQ-DR2)).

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

- **Defaults and limits:** Maximum snapshot payload `1 MiB` (`413 Payload Too Large` when exceeded); identical `content_hash` payloads return `200 OK` as a no-op; the Roadmap Web UI marks entries stale if `synced_at` is older than `24h`.

### 4.2 Pure Snapshot Diff, Stable Repo Keys, and Rename Drift

A pure snapshot-matching function takes `(previous_entries, incoming_entries)` and computes `(added, updated, removed, suspected_renames)` without touching disk or SQLite.

1. **Doc-backed entries (preferred):** If the roadmap bullet links to a design or plan file (e.g., `docs/design/scoped-docs-and-roadmaps.md`), its stable repo key is that repo-relative path. Rewording the bullet title never breaks watchers or dependencies.
2. **Heading-backed entries:** Standalone bullets without a linked doc key by `(roadmap_path, section_slug, normalized_item_slug)`.
3. **Rename-drift catch-up:** When a sync removes one heading-backed key and adds one new key in the same section with normalized token Jaccard similarity `>= 0.5` (exact tokenizer delegated to implementer), Flapboard marks the materialized ticket as needing rebind and notifies the owning project's watcher on its next catch-up instead of silently orphaning subscribers.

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
| Synced roadmaps go stale if hooks aren't wired | Trigger `roadmap sync` in `tillr` post-land hooks / CI, and display `synced_at` age (`> 24h` stale badge) in the Roadmap UI. |
| Cross-compartment leak via search or counts | Enforce `read`/`discover` filtering inside `internal/policy` before SQLite query results or counts are returned ([§3.1](#31-compartments-and-read--discover-policy)). |

## 8. What Done Looks Like

- Running `flapboard roadmap sync` in an adopted repo populates the project's **Roadmap** tab and `flapboard roadmap <project>` without adding any Flapboard IDs to `docs/roadmap.md`, and re-running with unchanged content returns `200 OK` as a no-op.
- Running `flapboard watch` or `flapboard comment` against an unmaterialized roadmap key creates exactly one `kind: roadmap` ticket visible on the Roadmap tab (not the default ticket queue).
- Calling `flapboard show`, `flapboard search`, or `flapboard roadmap` from a token in a disallowed compartment returns `404` / empty results with zero leakage in counts or sidebar listings, and `flapboard policy explain --action read ...` reports the exact governing compartment rule.

## 9. Open Questions and Decision Ledger

### Open Questions

1. 💬 **OQ-DR1: Where should a project declare which roadmap items and docs are visible to other compartments?**

   A project maintainer adopts a repo with both public user guides and private internal design notes, and wants peer agents in another compartment to see only the public items. They run `flapboard roadmap sync` and `flapboard docs sync` after updating `docs/roadmap.md`. Today there is no visibility metadata schema, so syncing either exposes everything in the snapshot or hides everything as `private`. We need to choose where authors declare visibility (`public`, `peers`, `private`) without polluting repository Markdown with Flapboard-specific IDs.

   - **A — Sidecar rules in `project.yaml` plus optional `audience` frontmatter on design/guide docs.** Keeps `docs/roadmap.md` clean while letting individual design/guide docs opt into `public` or `peers` in one frontmatter line; defaults to `private` when omitted.
   - **B — Inline visibility tags inside `docs/roadmap.md` and doc Markdown.** Authors annotate each roadmap bullet directly (for example `[audience:peers]`); self-contained in Markdown, but adds Flapboard-specific syntax to repo files.
   - **C — Hub-only UI/CLI tagging after sync.** Everything syncs as `private` and the admin marks items visible in Flapboard's Web UI or CLI; keeps repos untouched, but newly added roadmap items stay invisible until manually tagged.

   <!-- vantage: question id=OQ-DR1 leaning="A (Sidecar rules + optional doc frontmatter) — keeps roadmap Markdown clean while letting individual design/guide docs opt into visibility in one line." -->

   _Leaning:_ A (Sidecar rules + optional doc frontmatter) — keeps roadmap Markdown clean while letting individual design/guide docs opt into visibility in one line.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-DR2: When two hubs are bridged (such as personal ↔ family), should synced items cross automatically or wait in `/outbox`?**

   An administrator pairs a personal Flapboard hub with a family hub so household tasks and shared projects appear on both boards. A user or agent creates or updates a ticket on an allowlisted project on the personal hub. Today there is no bridge transport or approval rule, so nothing crosses between hubs. We need to choose whether bridged writes sync automatically or queue for human `/outbox` approval.

   - **A — Auto-sync allowlisted projects on same-trust bridges; `/outbox`-gate bridges across different trust boundaries.** Paired personal ↔ family projects sync tickets and comments automatically once allowlisted, while a bridge crossing between work and personal requires `/outbox` approval; adds one trust-mode setting per bridge.
   - **B — Gate every cross-bridge write in `/outbox`.** Every ticket or comment crossing any bridge waits for a human click; maximum safety, but turns normal family board updates into approval clicks.
   - **C — Auto-sync all allowlisted bridge traffic with no `/outbox` gate.** Simplest transport once a project is allowlisted, but any misconfigured bridge project exports items immediately without review.

   <!-- vantage: question id=OQ-DR2 leaning="A (Auto-sync allowlisted same-trust bridges; gate cross-trust bridges) — keeps family coordination frictionless while preserving a human gate across work/personal boundaries." -->

   _Leaning:_ A (Auto-sync allowlisted same-trust bridges; gate cross-trust bridges) — keeps family coordination frictionless while preserving a human gate across work/personal boundaries.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-DR3: When a synced roadmap item disappears from `docs/roadmap.md`, what should happen to its materialized ticket?**

   A peer agent previously watched or commented on a roadmap item, materializing a `kind: roadmap` ticket, and later the owning repo removes that bullet from `docs/roadmap.md`. The repo runs `flapboard roadmap sync` on its next commit. Today there is no rule for deleted roadmap keys, so subscribers cannot tell whether the item shipped or was cancelled. We need to choose how the hub transitions the materialized ticket when its source key vanishes without matching a rename.

   - **A — Move the ticket to `needs_info` and wake the owning project's watcher to confirm shipped (`resolved`) or dropped (`closed`).** Gives every subscriber an accurate resolution (`resolved` vs. `closed`) without guessing, at the cost of one quick watcher turn.
   - **B — Auto-close the ticket as `closed` immediately on sync.** Zero watcher turns, but subscribers cannot distinguish a shipped milestone from a cancelled one.
   - **C — Leave the ticket `open` with a `source_missing` warning badge.** Never closes anything automatically, but leaves stale roadmap tickets open indefinitely until a human cleans them up.

   <!-- vantage: question id=OQ-DR3 leaning="A (Move to needs_info and wake owning watcher) — gives subscribers an accurate shipped-vs-dropped outcome without guessing." -->

   _Leaning:_ A (Move to needs_info and wake owning watcher) — gives subscribers an accurate shipped-vs-dropped outcome without guessing.

   **Answer:**
   > _(empty — fill in when decided)_

### Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | Single-operator hubs with compartment isolation + single-admin consumer access + bounded bridge | 2026-12-11 | [§3](#3-audience-compartments-visibility-and-bridging) | — |
| D2 | Network-first HTTP sync with zero Flapboard IDs in repos and lazy materialization | 2026-12-11 | [§4](#4-network-first-sync-and-lazy-materialization) | — |
| D3 | Item/tag-level visibility in `internal/policy` (no on-the-fly LLM synthesis) | 2026-12-11 | [§1](#1-verdict-and-core-principles) | — |

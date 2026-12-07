---
title: "Flapboard — Founding Design"
status: approved-pending-review
updated: 2026-12-06
tags: [agentic, ticketing, go, sqlite, fts5, sse, design]
summary: "Design for flapboard, a standalone, composable, local-first cross-agent ticketing and feedback hub with plain Markdown canonical storage, an ephemeral SQLite FTS5 index, an append-only event log, live SSE pub/sub watch, and a minimal embedded read-only web UI."
---

# Flapboard — Founding Design

**Status:** Final draft (ready for sign-off before scaffolding and implementation planning).  
**Repository & binary:** `mschulkind-oss/flapboard` (`flapboard`).

> [!NOTE]
> Decisions settled with the maintainer are marked **[Decided]**. Sensible defaults left to the builder are marked **[Proposal / Builder call]** and can be overridden during review.

---

## 1. Intent and the Why

Consumer software projects often run inside isolated sandboxes or containers (such as `yolo-jail`) and depend on upstream tools and libraries. When an agent in a consumer workspace hits a bug, needs a missing feature, or wants to ask a design question of an upstream tool, feedback today relies on manual human shuttling:

1. A consumer agent writes notes into a Markdown file in its own repository.
2. The human operator manually copies that note to the upstream repository.
3. The upstream maintainer or agent replies, and the human manually relays the answer back.

That loop is slow, lossy, and one-way:
- Consumer agents cannot search whether another consumer already filed the same issue or add a second reproduction case to an existing thread.
- Upstream agents cannot ask a clarifying question and get a timely answer without the human acting as a clipboard.
- Neither side can subscribe to updates on a ticket or project queue and react automatically when status changes.

**What `flapboard` does:** Provide a lightweight, local-first, two-way ticketing and feedback hub that isolated agents and upstream maintainer sessions talk to over HTTP/SSE and a CLI—plus a minimal read-only web UI for humans to glance at the board. Consumer agents file bugs, feature requests, ideas, questions, and tasks; search existing tickets across consumers to avoid duplicates; attach repros and follow-up comments; and watch filtered ticket sets for live updates.

---

## 2. Goals, Non-Goals, and Anti-Goals

### Goals

- **Replace manual cross-sandbox relay on a single machine first:** Deliver immediate, standalone value for local jailed agents and upstream maintainer sessions with zero external services (no Redis, Postgres, NATS, or Dolt).
- **Full two-way ticket lifecycle:** Filing, structured status updates, threaded comments/repros, full-text search (SQLite FTS5), and live pub/sub watch over filtered ticket sets.
- **Canonical / ephemeral storage split:** Keep durable truth outside SQLite so deleting `flapboard.db` loses only transient watch cursors and delivery state.
- **Minimal read-only web UI in v1 [Decided]:** Embed a clean, server-rendered read-only board and ticket viewer in the single Go binary (zero Node/JS build pipeline) so humans can browse, filter, and search tickets in a browser.
- **Composable by default:** Expose clean seams for an optional front-door authz/gating gateway, downstream execution queues (such as `tillr`), private companion sync (such as `swarf`), and external two-way tracker adapters (GitHub Issues, Forgejo, Jira).
- **Generic and open-source:** Ship as a single, self-contained Apache-2.0 Go binary with no private assumptions baked in.

### Non-Goals

- **Rich authorization or trust-boundary enforcement inside `flapboard`:** V1 uses simple bearer tokens with shared visibility across consumers on the host. Boundary enforcement, per-actor ACLs, and cross-boundary forwarding belong to an optional gateway sitting in front.
- **Receiving-side gating, triage policies, or escalation ladders in v1:** V1 relies on the receiving agent's judgment. Gating and policy enforcement layer on later via a gateway or receiving-side connectors.
- **Multi-machine P2P mesh:** Network ownership is one hub per trust boundary/host. Cross-machine or cross-org usage happens by reaching one hub over HTTP (e.g., Tailscale/gateway), syncing local canonical files between sessions via `swarf`/Git, or backing a project with a shared external tracker.
- **Interactive web editor or binary file hosting in v1:** The v1 web UI is strictly read-only, and repros/logs stay inline in Markdown (no binary attachment storage in v1).

### Anti-Goals

Even if the system technically works, it is a failure if it becomes any of the following:

- **Not a bloated Jira clone:** No custom workflow state-machine builders, sprints, story points, burndown charts, or sprawling admin panels.
- **Not a duplicate authorization gateway:** Must not grow its own grant language, boundary taxonomy, or routing/gating engine.
- **Not a public-repo leak vector:** Local agent ticket chatter, scratch repros, and cross-project feedback must **never** be written into a target OSS project's Git repository.
- **Not an irreplaceable SQLite snowflake:** If the SQLite file is corrupted or deleted, `flapboard` must rebuild its entire ticket state and FTS5 search index cleanly from the canonical backing store without data loss.

---

## 3. Constraints

1. **Single-machine v1 first [Decided]:** Prove the workflow on one developer machine across local `yolo-jail` containers before expanding to multi-machine setups.
2. **Simple v1 auth with shared visibility [Decided]:** V1 uses static bearer token(s) only. All consumers sharing a hub can search, read, and comment on tickets for projects hosted on that hub—matching how humans use an issue tracker to deduplicate reports and pile on repros.
3. **Receiving-side gating deferred past v1 [Decided]:** Do not block v1 on policy engines or approval gates. Design the HTTP/SSE and actor-header seams so a reverse-proxy gateway can sit in front later without rewriting `flapboard`.
4. **Go single binary, standard tooling [Decided]:** Single Go binary (CLI + daemon + embedded read-only web UI), using an existing Go in-process pub/sub library rather than hand-rolling a bespoke broker, and SQLite (with FTS5) for local indexing.
5. **Jail-friendly transport [Proposal / Builder call]:** Isolated agents have no filesystem mount to the host's ticket store; they talk to the hub strictly over HTTP/SSE (e.g., `http://127.0.0.1:8311` via host-to-jail port forwarding) using a bearer token passed via environment variable or config file.

---

## 4. Approaches Considered

| Approach | Summary | Trade-offs | Verdict |
| :--- | :--- | :--- | :--- |
| **A. Extend a personal mailbox/gateway with ticket lifecycles** | Generalize one-shot letters into stateful tickets with comments, statuses, FTS5 search, and watches. | Reuses grants and boundary logic immediately, but tangles shared project-level ticketing with strict per-boundary messaging and forces every user of cross-agent ticketing to adopt the gateway. | **Rejected** (kept as a seam: a gateway sits *in front* optionally). |
| **B. Run an OSS issue tracker behind an agent proxy** | Deploy Forgejo, Gitea, or Plane locally and wrap it in a thin CLI/watch proxy. | Mature human UI immediately, but heavy operational overhead (containers, DB migrations) for a single-machine dev loop, awkward low-latency filtered pub/sub, and cannot treat plain private Markdown files as canonical truth. | **Rejected** (kept as a seam: external trackers connect via optional two-way `SyncAdapter`s). |
| **C. Standalone composable ticketing hub with canonical/ephemeral split** | Build a small, generic Go hub with plain-file or external-tracker canonical storage, a rebuildable SQLite FTS5 index + event log, in-process SSE pub/sub, and a thin embedded read-only web UI. | Keeps every tool sharp, zero external daemons in v1, open-sourceable, and composes cleanly in every direction. | **Chosen [Decided]** |

---

## 5. The Design

### 5.1 System Topology and Trust Boundaries

One `flapboard` instance owns the local sandboxes inside a single trust boundary (one host in v1). Crossing trust boundaries or organizations happens via an optional reverse-proxy gateway or a shared external tracker.

```mermaid
flowchart LR
    subgraph Sandboxes["Consumer & Maintainer Sandboxes"]
        CA["Consumer Agent\n(flapboard CLI)"]
        UA["Upstream Maintainer Agent\n(flapboard CLI / watch)"]
    end

    subgraph OptionalGW["Optional Gateway (Post-v1)"]
        GW["Optional Gateway\n(authz, boundaries, gating)"]
    end

    subgraph Hub["Flapboard (Single Go Binary on Host)"]
        API["HTTP + SSE API\n(Bearer auth)"]
        WEB["Read-Only Web UI\n(embedded html/template)"]
        BUS["In-Process Pub/Sub\n(existing Go lib)"]
        DB["Ephemeral SQLite\n(cache + FTS5 + event log)"]
        API --> DB
        API --> BUS
        DB --> BUS
        WEB --> DB
        WEB --> BUS
    end

    subgraph Canonical["Canonical Source of Truth (per project)"]
        LOCAL["Local Mode:\nPrivate Markdown/YAML Store\n(optional swarf sync)"]
        EXT["External-Tracker Mode:\nGitHub Issues / Forgejo / Jira\n(via SyncAdapter)"]
    end

    subgraph Consumers["Downstream Consumers"]
        QUEUE["Execution Queue / tillr\nIntake & Output Connector"]
    end

    CA -->|"v1 direct HTTP/SSE"| API
    UA -->|"v1 direct HTTP/SSE"| API
    CA -.->|"post-v1 gated"| GW
    GW -.->|"X-Actor + X-Scope-Project"| API
    API --> LOCAL
    API --> EXT
    BUS -->|"SSE watch"| QUEUE
    QUEUE -->|"status / comments"| API
```

---

### 5.2 Data Model and Ephemerality / Source-of-Truth Split

**Core invariant [Decided]:** Keep as little durable ownership in SQLite as possible. Deleting `flapboard.db` and restarting (or running `flapboard reindex`) must reconstruct all tickets, comments, next-sequence counters, and FTS5 search indexes from the canonical store. The only state permitted to be ephemeral in SQLite is transient watch cursors / event sequence numbers and idempotency cache entries.

Each configured project runs in one of two storage modes (v1 ships Local Mode; External-Tracker Mode uses the same internal `Store` / `SyncAdapter` seam):

#### Mode 1: Local Mode (v1 Default) [Decided]

- Canonical state lives as **plain Markdown files with YAML frontmatter** in a **separate private directory** configured on the host (e.g., `~/.local/share/flapboard/store/` or a `swarf`-managed directory).
- Local ticket files are **never** stored inside a target OSS project's Git repository.
- **Directory layout [Decided / Builder call]:** One directory per adopted project (with a canonical `project.yaml` metadata file), plus a built-in `inbox` holding queue for untargeted tickets. Inside each project, one directory per ticket using the full slugged display ID (`<ID>-<slug>`), with separate immutable files for comments:
  ```text
  <store>/
    inbox/                              # Built-in holding queue (when --project is omitted)
      INBOX-42-audio-device-busy/
        ticket.md
    <project>/
      project.yaml                      # slug, display_name, description, id_prefix, kinds
      TILLR-14-sse-reconnect-drops/
        ticket.md                       # YAML frontmatter + Markdown body (includes aliases on move)
        comments/
          20261206T005000Z-<ulid>.md    # YAML frontmatter (id, author, created_at) + Markdown body
  ```
  Writes use atomic temp-file + `rename` so a crash or concurrent sync never observes a half-written file.
- **No implicit project creation [Decided]:** Projects are never auto-created on `file`. Filing with `--project <slug>` requires `<slug>` to be adopted via `flapboard adopt <slug>` (returning a clear error otherwise). Omitting `--project` files into the built-in `inbox` holding queue, where a triage workflow (`tillr` `-p` or human) or a later `flapboard adopt` / `flapboard move` routes items to their destination project.
- **Write ordering [Proposal / Builder call]:** Canonical files are always written *before* SQLite. On a mutation, the hub acquires a per-ticket (or per-project on create) mutex, atomically writes `ticket.md` or the new comment file, then updates SQLite + appends to `events` + publishes to the in-process pub/sub bus. If the SQLite step fails after the file write succeeds, the hub returns an error and flags/triggers a reindex so SQLite reconciles with disk state.
- **Companion sync (`swarf`):** Local stores assume single-writer or sync-between-sessions (simultaneous multi-machine writes go through a single hub over HTTP or an external tracker). When remote changes arrive via `swarf`, an `on_pull` hook calls `POST /v1/admin/reindex` (or `flapboard reindex`).

#### Mode 2: External-Tracker Mode (Seam in v1, Built Incrementally) [Decided]

- For projects backed by an external tracker (GitHub Issues, Forgejo, Jira), **the external tracker is the durable source of truth**.
- `flapboard`'s SQLite database acts strictly as a rebuildable cache, FTS5 search index, and live pub/sub bus.
- Writes go write-through via `SyncAdapter`; external human edits are pulled via polling or webhooks and fanned out over the same SSE stream.

---

### 5.3 Ticket Schema, IDs, Lifecycle, FTS5 Search, and Pub/Sub Watch

#### Ticket ID Scheme [Decided]

- **Canonical ID:** Sequential per project: `<PROJECT_PREFIX>-<N>` (e.g., `TILLR-14`, `FLAPBOARD-3`). Easy to speak via speech-to-text (*"tillr 14"*) and conveys chronological order. Next number on rebuild is `max(existing N on disk) + 1`, preserving 100% SQLite ephemerality.
- **Auto-generated slug:** Derived from the ticket title at creation (lowercase ASCII kebab-case, capped at ~4–5 words / ~36 chars, e.g., `sse-reconnect-drops`).
- **Display ID & directory name:** `<ID>-<slug>` (e.g., `TILLR-14-sse-reconnect-drops`) so humans reading agent output or browsing files immediately recognize the ticket without looking it up.
- **Forgiving lookup:** CLI and HTTP endpoints accept **either** the canonical ID (`TILLR-14`, case-insensitive) **or** any `<ID>-<slug>` form (`TILLR-14-sse-reconnect-drops`), resolving strictly by the canonical `<ID>` prefix so title edits never break links.

#### Ticket Schema [Decided core fields; details are Proposal / Builder call]

| Field | Type | Notes |
| :--- | :--- | :--- |
| `id` | string | Canonical sequential ID (`TILLR-14`). |
| `slug` | string | Auto-generated short title slug (`sse-reconnect-drops`). Display ID is `<id>-<slug>`. |
| `project` | string | **[Decided]** Lowercase slug of an adopted project (e.g., `tillr`, `family`, `coloring-books`), or built-in `inbox` when omitted on `file`. Never auto-created implicitly. |
| `aliases` | `[]string` (optional) | Prior canonical IDs preserved across `flapboard move` (e.g., `["INBOX-42"]`) so old links and references continue resolving cleanly. |
| `kind` | string | **[Decided]** Defaults to `bug \| feature \| idea \| question \| task`. Projects may optionally configure a custom `kinds` list in hub config. |
| `title` | string | Single-line summary. |
| `body` | string | Markdown description (inline repros/logs up to 256 KB; no binary attachments in v1). |
| `status` | enum | `open`, `triaged`, `in_progress`, `needs_info`, `resolved`, `closed`, `wontfix`. Fixed small set in v1. |
| `priority` | enum (optional) | `low`, `normal`, `high`, `urgent` (default: `normal`). |
| `labels` | `[]string` | Freeform tags (e.g., `repro-attached`, `ready`, `breaking`). |
| `reporter` | string | Actor identifier (e.g., `project:consumer/agent`, `maintainer`). |
| `assignee` | string (optional) | Actor identifier of the owning session/person. |
| `context` | map[string]string (optional) | Structured provenance metadata (e.g., `source_repo`, `snapshot_commit`, `binary_version`, `jail`). |
| `external_ref` | object (optional) | `{adapter, key, url, etag, synced_at}` for external-tracker sync. |
| `created_at` | RFC 3339 UTC | Creation timestamp. |
| `updated_at` | RFC 3339 UTC | Last mutation timestamp (ticket edit or new comment). |

#### Comment Schema [Proposal / Builder call]

| Field | Type | Notes |
| :--- | :--- | :--- |
| `id` | string | ULID (lexicographically sortable by time). |
| `ticket_id` | string | Canonical parent ticket ID (`TILLR-14`). |
| `author` | string | Actor identifier. |
| `body` | string | Markdown prose, repro steps, logs, or replies (up to 256 KB). |
| `created_at` | RFC 3339 UTC | Creation timestamp. |

#### Full-Text Search (SQLite FTS5) [Decided]

- SQLite FTS5 virtual table indexes ticket `title`, `body`, `labels`, and concatenated comment `body` per ticket.
- Queries combine FTS5 match expressions with structured filters (`project`, `status`, `kind`, `label`, `reporter`, `assignee`).
- Search returns ranked ticket summaries with a highlighted snippet from either the ticket body or the matching comment.

#### Append-Only Event Log and Built-In Pub/Sub Watch [Decided]

- **Event log:** Every state change (`ticket.created`, `ticket.updated`, `ticket.status_changed`, `ticket.moved`, `comment.created`, `sync.external_updated`) writes an immutable row to SQLite `events` with monotonically increasing `seq`, `epoch` (UUID generated when `flapboard.db` is created or rebuilt), `type`, `project`, `ticket_id`, `actor`, `timestamp`, and compact JSON `payload`.
- **In-process pub/sub:** After committing the canonical write and SQLite transaction, the hub publishes the event to an existing lightweight Go pub/sub library.
- **Transport:** Server-Sent Events (SSE) over `GET /v1/events`, supporting `Last-Event-ID` and `since=<epoch>:<seq>`.
- **Filtering:** Repeatable query params `project`, `ticket`, `status`, `kind`, `type`, plus `since`. Filters on `status` and `kind` evaluate against the ticket's current state at emission time.
- **Gapless catch-up & rebuild resilience:** Subscribe to live bus first, replay SQLite events with `seq > since`, then drain live channel deduplicating by `seq`. If a client presents a stale `epoch`, emit `event: resync_required` with the new `epoch` and head `seq`.

---

### 5.4 CLI, HTTP/SSE API, and Embedded Read-Only Web UI

A single Go binary serves all roles:
- **Host daemon / admin commands:** `flapboard init`, `flapboard serve`, `flapboard reindex`, `flapboard doctor`.
- **Client CLI commands (run inside sandboxes or on host):** `file`, `comment`, `show`, `list`, `search`, `update`, `move`, `adopt`, `projects`, `watch`.

#### Configuration & Environment [Proposal / Builder call]

- **Host bootstrap (`flapboard init`):** Initializes config (default `~/.config/flapboard/`), creates the private canonical store and SQLite path, and generates an initial bearer token (`0600` file, printed once). Multiple named bearer tokens are supported in config for clean rotation.
- **Client environment:**
  - `FLAPBOARD_URL` (e.g., `http://127.0.0.1:8311`)
  - `FLAPBOARD_TOKEN` (bearer token)
  - `FLAPBOARD_ACTOR` (default actor identity, overridable with `--as`)
- All client commands support `--json` (NDJSON for `watch`) plus concise human-readable output displaying `<ID>-<slug>`.

#### CLI Surface [Decided core verbs; flags are Proposal / Builder call]

| Command | Purpose | Key Flags / Behavior |
| :--- | :--- | :--- |
| `flapboard file` | Create a new ticket. | `--project` (optional; omits into `inbox`; refuses unadopted slugs), `--kind`, `--title`, `--body` (or `--body-file` / stdin), `--label` (repeatable), `--priority`, `--context key=val` (repeatable), `--as`. Prints display ID (`TILLR-14-sse-reconnect-drops`) or JSON. |
| `flapboard adopt <slug>` | Register/adopt a new project (`project.yaml`). | `--name`, `--description`, `--prefix`, `--kind` (repeatable), `--from-inbox <query>`, `--as`. |
| `flapboard projects` | List adopted projects (and `inbox`) with metadata & counts. | `--json`. Gives callers/prompts the full project directory before filing or routing. |
| `flapboard move <id>` | Move a ticket to another adopted project. | `--to <project>`, `--as`. Reassigns sequential ID, preserves old ID in `aliases`, emits `ticket.moved`. |
| `flapboard comment <id>` | Append a comment or repro. | Accepts `TILLR-14` or `TILLR-14-<slug>`. `--body` (or `--body-file` / stdin), `--as`. |
| `flapboard show <id>` | Display full ticket and comment thread. | `--comments=true` (default), `--json`. |
| `flapboard list` | List tickets matching filters. | `--project`, `--status`, `--kind`, `--label`, `--reporter`, `--assignee`, `--limit`, `--updated-since`. |
| `flapboard search <query>` | Full-text search across tickets and comments (FTS5). | Same filter flags as `list`; returns ranked matches with snippets. |
| `flapboard update <id>` | Mutate ticket metadata or status. | `--status`, `--priority`, `--assignee`, `--add-label`, `--remove-label`, `--title`, `--as`. |
| `flapboard watch` | Stream live events matching filters. | `--project`, `--ticket`, `--status`, `--kind`, `--type`, `--since <cursor>`, `--once`, `--json` (NDJSON). |

#### HTTP/SSE API Surface [Proposal / Builder call]

- `Authorization: Bearer <token>` required on all `/v1/*` endpoints (except `/v1/health`).
- **Actor attribution & trusted-proxy scope enforcement:**
  - In standalone v1, write endpoints (`POST`/`PATCH`) require non-empty `X-Actor` (`400 Bad Request` if missing); read endpoints (`GET`) do not.
  - Under `flapboard serve --trust-actor-header`, the hub binds to loopback and trusts a reverse-proxy gateway to overwrite `X-Actor` and attach `X-Scope-Project: <project>`. When `X-Scope-Project` is present, all collection/search/SSE and item-addressed endpoints enforce strict project isolation (`404 Not Found` on cross-project access).
- **Idempotent writes (`Idempotency-Key`):** `POST /v1/tickets` and `POST /v1/tickets/{id}/comments` honor an optional `Idempotency-Key` header via SQLite deduplication so retrying gateways never create duplicates.
- **Endpoints:**
  - `GET /v1/health` — liveness + current `epoch` + store mode.
  - `GET /v1/projects` — list adopted projects (and `inbox`) with metadata and open/total counts.
  - `POST /v1/projects` — adopt a new project (`project.yaml`).
  - `POST /v1/tickets` — create ticket (defaults to `inbox` when `project` is omitted; `404` on unadopted `project`).
  - `GET /v1/tickets` — filtered list.
  - `GET /v1/tickets/{id}` — ticket + comments (accepts `TILLR-14`, `TILLR-14-<slug>`, or moved-from alias like `INBOX-42`).
  - `PATCH /v1/tickets/{id}` — partial update.
  - `POST /v1/tickets/{id}/move` — move ticket to another adopted project, recording prior ID in `aliases`.
  - `POST /v1/tickets/{id}/comments` — append comment.
  - `GET /v1/search?q=...` — FTS5 search + structured filters.
  - `GET /v1/events` — SSE event stream.
  - `POST /v1/admin/reindex` — rebuild/refresh SQLite index from canonical store.

#### Embedded Read-Only Web UI [Decided in v1; implementation details are Proposal / Builder call]

- **Zero JS build pipeline:** Server-rendered Go `html/template` pages + static CSS embedded directly via `//go:embed` (tracked in Git so `go install ...@latest` always compiles cleanly with all assets present).
- **`just dev` live reload [Decided]:** Provide a `just dev` recipe (using `air` or `watchexec` + a dev flag that reads templates/CSS from disk rather than `go:embed`) so Go code, HTML templates, and CSS reload automatically while developing.
- **Routes (loopback-only by default, disabled or auth-gated if bound beyond loopback):**
  - `GET /` — Split-flap-inspired board view: project/status/kind filter bar, FTS5 search box, and ticket rows showing `<ID>-<slug>`, status badge, kind, priority, reporter, and updated timestamp. Optional tiny vanilla `EventSource` snippet to auto-refresh the board when new events arrive.
  - `GET /tickets/{id}` — Ticket detail page with safely rendered Markdown body, structured `context` metadata table, and chronological comment thread.
- **Strictly read-only in v1:** No forms, no mutations, no CSRF surface.

---

### 5.5 Connector Seams (Designed In, Built Incrementally)

None of these connectors are required for v1 to ship, but v1 preserves their exact seams:

1. **Optional Authz / Gating Gateway:** Sits in front as a reverse proxy using `--trust-actor-header`, `X-Actor`, `X-Scope-Project`, and `Idempotency-Key`.
2. **Execution Queue & Triage Connector (`tillr`):** External process watching SSE events (`status=triaged` / `label=ready`) to enqueue work and posting status/commit updates back via CLI/HTTP — as well as an optional standalone `-p` triage invocation watching `project=inbox, status=open` to route unassigned items using `flapboard projects` + `flapboard move`.
3. **External Two-Way Sync Adapters (`SyncAdapter`):** Internal Go interface (`Pull`, `PushTicket`, `PushComment`) + `external_ref` on tickets for future GitHub Issues, Forgejo, or Jira backends.

---

## 6. Prior Art & Related Work

- **`beads` (`gastownhall/beads`):** Compact agent-oriented CLI ergonomics and tracker-sync reconciliation patterns.
- **`mcp_agent_mail`:** Asynchronous agent-to-agent threaded messaging and search ergonomics.
- **GitHub Issues / Linear MCPs:** Canonical filter shapes agents already know how to call.
- **Canonical-file + rebuildable-SQLite-FTS5 pattern:** Atomic Markdown/YAML canonical files on disk paired with a disposable SQLite + FTS5 index and `doctor`/`reindex` recovery commands.

---

## 7. What's Left to the Builder

The builder may settle the following without coming back for sign-off:

- **Go library choices:** In-process pub/sub package, SQLite driver (`modernc.org/sqlite` pure-Go vs. CGO `mattn/go-sqlite3` with FTS5), Markdown renderer for the read-only web UI (e.g., `goldmark` with safe HTML defaults), and HTTP router (Go 1.22+ `net/http` patterns or `chi`).
- **SQLite DDL and FTS5 details:** Table schemas, indexes, FTS5 tokenizer (`porter unicode61` recommended), and snippet formatting.
- **File I/O mechanics:** YAML frontmatter parser, atomic write helper, per-project/per-ticket mutexes, and incremental vs. full reindex heuristics.
- **CLI & Web UI ergonomics:** Flag short-names, table formatting, exit codes, stdin handling, CSS styling of the read-only board, and SSE heartbeat interval (15–30s).
- **Operational defaults:** Default bind address (`127.0.0.1:8311`), `flapboard doctor` checks, standard JSON error envelope (`{error, code}`), and optional optimistic concurrency (`If-Match` / `updated_at` check on `PATCH`).

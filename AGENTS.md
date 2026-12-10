# flapboard — Agent Guide

Repo-specific guidance only. Portfolio-wide standards live in user-level agent config and the OSS playbook.

## Architecture & Invariants

- **Canonical / ephemeral split:** Markdown files with YAML frontmatter in `<store>/<project>/<ID>-<slug>/ticket.md` (and `comments/<timestamp>-<ulid>.md`) are the single source of truth. SQLite (`flapboard.db`) is strictly ephemeral (index, FTS5, event log, idempotency cache) and must always be rebuildable via `flapboard reindex` without data loss.
- **Safe client/server transitions (operating principle):** Because CLI binaries (rolled via yolo packs across workspaces) and the host hub daemon (deployed separately) can run at different versions, every wire, HTTP route, CLI flag, and on-disk YAML change MUST be additive and backwards-compatible across skewed versions:
  - Accept both old and new names/aliases/routes during bridge releases (e.g. `--siding` and `--external`, `/sidings` and `/external`, `type: siding` and `type: external`).
  - Keep on-disk YAML values readable by older binaries during bridge releases so rollbacks never fail.
  - Only remove deprecated aliases or routes in a later release after both the host daemon and workspace packs have rolled past the bridge release.
- **Write ordering:** Always acquire the store mutex and atomically write canonical Markdown (`temp file + rename`) *before* updating SQLite and publishing to the in-process pub/sub bus.
- **Ticket IDs:** Sequential canonical IDs (`<PROJECT>-<N>`, e.g., `TILLR-14`) with auto-generated short title slugs (`TILLR-14-sse-reconnect-drops`). All CLI and HTTP lookups accept either `<ID>` (case-insensitive), `<ID>-<slug>`, or a moved-from alias, resolving strictly by canonical ID.
- **Explicit project adoption & `inbox`:** Projects are explicitly adopted via `<store>/<project>/project.yaml` (`flapboard adopt`); filing never auto-creates projects. Untargeted `file` calls default to the built-in `inbox` holding queue, and `flapboard move` reassigns a sequential ID in the destination project while preserving previous IDs in `aliases`.
- **Kinds:** Default `bug | feature | idea | question | task | discussion`, with optional per-project `kinds` override in `project.yaml` or `config.yaml`.
- **Branching discussions:** Comments get sequential per-ticket IDs (`c1`, `c2`, …), support arbitrary-depth replies via `parent_id` (`--reply-to`), and can be resolved/reopened (`PATCH /v1/tickets/{id}/comments/{cid}`).
- **Searchable project metadata:** `project.yaml` stores optional `repo`, `keywords`, and `metadata` key-value pairs searchable via `GET /v1/projects?q=...` and `flapboard projects --query`.
- **Trusted-proxy seam:** `flapboard serve --trust-actor-header` trusts `X-Actor` and enforces strict `X-Scope-Project` isolation on collection, search, SSE, and item-addressed routes (`404` on cross-project access).
- **Embedded read-only Web UI:** `internal/web/` embeds HTML templates and CSS via `//go:embed` (tracked in Git so `go install ...@latest` always compiles cleanly). Under `--dev`, templates/CSS are read from disk for live reload.

## Project Structure

- `cmd/flapboard/`: Binary entry point.
- `internal/model/`: Ticket, Comment, Event, and ID/slug parsing types.
- `internal/config/`: Hub config (`config.yaml`), token loading, and per-project kind validation.
- `internal/store/`: Canonical `MarkdownStore` (atomic I/O, per-project sequencing, `SyncAdapter` seam).
- `internal/index/`: Ephemeral SQLite + FTS5 database, event log, idempotency cache, and reindex engine.
- `internal/hub/`: Coordinator tying `MarkdownStore` + `SQLite` index + `cskr/pubsub` together.
- `internal/server/`: HTTP + SSE API (`net/http`), bearer auth, trusted-proxy scoping, and read-only Web UI routes.
- `internal/web/`: Embedded `html/template` + CSS read-only split-flap board and ticket detail views.
- `internal/cli/`: Subcommands (`init`, `serve`, `adopt`, `projects`, `file`, `move`, `comment`, `show`, `list`, `search`, `update`, `watch`, `reindex`, `doctor`).
- `docs/design/founding.md`: Founding design document.

## Commands

- `just check`: Format, lint, and run all tests.
- `just check-ci`: Read-only verification gate (`gofmt`, `go vet`, `staticcheck`, `go test ./...`).
- `just dev`: Live-reload development server via `air` (`flapboard serve --dev`).
- `just build`: Build `./flapboard` binary.

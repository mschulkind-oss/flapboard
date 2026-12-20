# flapboard — Agent Guide

Repo-specific guidance only. Portfolio-wide standards live in user-level agent config and the OSS playbook.

Docs: [charter](./docs/charter.md) · [operating principles](./docs/operating-principles.md) · [roadmap](./docs/roadmap.md) · [glossary](./docs/glossary.md) · [founding design](./docs/design/founding.md)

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
- **Vite + React SPA:** the Web UI is a Vite + React single-page app in `frontend/`. Its build is mirrored into `web/dist/` and embedded via `//go:embed` (only `web/dist/.gitkeep` is tracked, so `go install ...@latest` compiles on a fresh checkout without npm). `/v1/ui/*` serves JSON view models built by `internal/web`; the SPA renders them. The Go HTML templates and `style.css` are retired.

## Project Structure

- `cmd/flapboard/`: Binary entry point.
- `internal/model/`: Ticket, Comment, Event, and ID/slug parsing types.
- `internal/config/`: Hub config (`config.yaml`), token loading, and per-project kind validation.
- `internal/store/`: Canonical `MarkdownStore` (atomic I/O, per-project sequencing, `SyncAdapter` seam).
- `internal/index/`: Ephemeral SQLite + FTS5 database, event log, idempotency cache, and reindex engine.
- `internal/hub/`: Coordinator tying `MarkdownStore` + `SQLite` index + `cskr/pubsub` together.
- `internal/server/`: HTTP + SSE API (`net/http`), bearer auth, trusted-proxy scoping, and read-only Web UI routes.
- `internal/web/`: Go view-model builders for `/v1/ui/*` (board, ticket, external, surveys, roadmap, outbox, feedback). `Render*` methods hand a view model to a sink and return `ErrHTMLRenderingRetired` when none is set. Also embeds `static/favicon.svg`.
- `frontend/`: Vite + React SPA source (`src/`), built into `web/dist/`.
- `internal/cli/`: Subcommands (`init`, `serve`, `adopt`, `projects`, `file`, `move`, `comment`, `show`, `list`, `search`, `update`, `watch`, `reindex`, `doctor`).
- [`docs/design/founding.md`](./docs/design/founding.md): Founding design document.

## Commands

- `just check`: Format, lint, and run all tests.
- `just check-ci`: Read-only verification gate (`gofmt`, `go vet`, `staticcheck`, `go test ./...`).
- `just dev`: Live-reload dev loop via `overmind`, which runs the Go backend (`air`, `flapboard serve --dev`) and Vite HMR from the Procfile.
- `just build`: Build `./flapboard` binary.

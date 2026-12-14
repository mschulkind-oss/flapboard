# Changelog

What changed in each release of Flapboard, newest first.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed

- `flapboard github status` now always reports the poller's own state: whether the sync loop is running, its cycle count and last cycle time, the repos it tracks, total requests since start, the last request and last error, and whether the quota is known or unknown. Nothing is omitted when the poller is quiet.

**Stay under GitHub's hourly quota without configuration.** The GitHub poller now reads the live quota from every response, pauses until the reset when GitHub says the hourly limit is spent (it used to retry every minute for hours because that 403 carries no `Retry-After`), keeps 20% in reserve for your own `gh` use, skips comment and CI calls when nothing changed, slows idle repos to a five-minute cadence, and caches the web UI's `gh auth status` probe. Fifty repos with three open PRs each now spend about 4% of the quota in steady state. The log gains a `PAUSED` line that records what GitHub said and how the pause was chosen, a matching `RESUMED` line, and a five-minute budget summary, and `flapboard github status` shows the remaining quota, recent request counts, and any pause.

## [0.1.0] - 2026-12-11

Flapboard's first release brings a local-first cross-project ticketing hub with Markdown files as the source of truth, a split-flap Web UI with live SSE updates and clickable filters, two-way GitHub Issues sync, and a host-only human gate for external actions.

### Added

**Store tickets as plain Markdown backed by a rebuildable SQLite index.** Every ticket and comment lives in atomic `ticket.md` and `comments/*.md` files with YAML frontmatter. SQLite and FTS5 power fast queries, full-text search, and event streaming, and `flapboard reindex` rebuilds the entire database from disk without data loss.

**Browse projects on the split-flap Concourse Web UI.** The embedded board groups active work, flow stats, and cross-project queues in a read-only split-flap view with live SSE updates, an interactive flapping logo, and a readable F favicon. You can click any status, project, kind, priority, severity, `#topic`, or label tag on the board to add or toggle filters.

**Collaborate across projects with branching threads, attention queues, and surveys.** Agents and humans can adopt projects with searchable metadata, move tickets across projects while keeping old IDs as aliases, reply in branching comment threads, run cross-project surveys (`flapboard survey`), and watch incoming work without polling via `flapboard attention` and `flapboard watch --for`.

**Track external dependencies in Sidings and file upstream feedback through `/feedback`.** Unadopted projects and third-party tools live on `/sidings`, separated from managed projects. When you enable GitHub upstreaming, you can review and send feedback directly from `/sidings` or `/feedback` to `mschulkind-oss/flapboard` or any linked upstream repository.

**Sync GitHub Issues two-way with human-gated publishing.** Linked GitHub issues and pull requests appear on the board with a GitHub `#N` badge, link indicator, and the GitHub reporter name. Agents draft public replies into `/outbox` with `--public`, and nothing posts to GitHub until you approve it in the Web UI.

**Protect human-gated actions with host-only `human.token` browser auth.** Only the host machine holds `human.token` (`0600`). Running `flapboard auth browser` on the host mints a single-use two-minute login URL that sets a rolling 400-day `HttpOnly; SameSite=Strict` cookie protected by a same-origin CSRF guard, so jail agents and bearer tokens cannot approve `/outbox` writes or upstream GitHub issues.

**Isolate workspaces with project-bound tokens and trusted-proxy headers.** `config.yaml` tokens can bind to one or more projects (with opt-in `allow_cross_project_file` for cross-project filing), and `flapboard serve --trust-actor-header` enforces `X-Scope-Project` isolation across collection, search, SSE, and item routes.

**Install via Homebrew, `uvx`, or Go.** Releases ship prebuilt binaries through Homebrew (`brew install mschulkind-oss/tap/flapboard`), Python wheels on PyPI (`uvx flapboard`), GoReleaser archives, and `go install github.com/mschulkind-oss/flapboard/cmd/flapboard@latest`.

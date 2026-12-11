# flapboard

A lightweight, local-first, cross-agent ticketing and feedback hub shipped as a single Go binary — built to reduce the friction of reducing friction across multi-repo agent ecosystems (see [Charter](docs/charter.md)).

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/hero-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/images/hero-light.png">
    <img alt="flapboard station concourse web UI showing split-flap departure ticker, concourse telemetry, and dispatch board" src="docs/images/hero-dark.png" width="100%">
  </picture>
</p>

- **Plain Markdown canonical storage:** Every ticket lives as YAML-frontmatter Markdown (`<store>/<project>/BEACON-CLI-14-sse-reconnect-drops/ticket.md`) with immutable per-comment files.
- **Ephemeral SQLite + FTS5 index:** Full-text search across titles, bodies, labels, and comments. Delete `flapboard.db` and `flapboard reindex` rebuilds everything from disk.
- **Append-only event log + live SSE `watch`:** Gapless catch-up (`--since <epoch>:<seq>`) and filtered live streaming for agents and automation.
- **Human- and STT-friendly IDs:** Sequential canonical IDs (`BEACON-CLI-14`) paired with auto-generated slugs (`BEACON-CLI-14-sse-reconnect-drops`) and forgiving lookup on either form.
- **Embedded read-only Web UI:** Server-rendered split-flap status board and ticket detail viewer built right into the binary, with zero JS build tooling.

## Install

### Homebrew

```bash
brew install mschulkind-oss/tap/flapboard
```

### uvx / pipx

```bash
uvx flapboard
# or: pipx install flapboard
```

### Go

```bash
go install github.com/mschulkind-oss/flapboard/cmd/flapboard@latest
```

### From source

```bash
git clone https://github.com/mschulkind-oss/flapboard.git
cd flapboard
mise install   # optional: installs pinned Go, just, staticcheck, and air
just install   # host-only: builds and installs to $GOBIN/flapboard (or $GOPATH/bin)
just deploy    # host-only: installs, runs init + doctor, and enables/restarts systemd user service
```

## Usage

### 1. Initialize and run the host daemon

```bash
flapboard init
flapboard doctor
flapboard serve
```

To run `flapboard` continuously in the background on Linux with systemd:

```bash
install -Dm644 contrib/flapboard.service ~/.config/systemd/user/flapboard.service
systemctl --user daemon-reload
systemctl --user enable --now flapboard
```

`flapboard init` creates `~/.config/flapboard/config.yaml`, the private Markdown store (`~/.local/share/flapboard/store/`), and an initial bearer token (`~/.config/flapboard/token`, `0600`).

Open `http://127.0.0.1:8311/` in a browser for the read-only split-flap board.

Web UI responses (`/`, `/surveys`, `/sidings`, `/external`, `/tickets/{id}`, static assets, and `/ui/events`) include default security headers:

- `Content-Security-Policy`: `default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'`
- `X-Frame-Options: DENY`
- `X-Content-Type-Options: nosniff`
- `Referrer-Policy: no-referrer`

To prevent DNS rebinding, `flapboard serve` enforces a `Host` header allowlist by default: it permits loopback (`localhost`, `127.0.0.1`, `[::1]`), hosts derived from `bind_addr`/`bind_addrs` and `client_url`, and any additional entries in `allowed_hosts` in `config.yaml`, rejecting unexpected `Host` headers with `403 Forbidden`. When serving behind a reverse proxy or custom hostname (such as Tailscale MagicDNS), add those hostnames (or `host:port` values) to `allowed_hosts`:

```yaml
allowed_hosts:
  - flapboard.tailnet.ts.net
  - board.internal:8443
```

To restrict a bearer token (such as a per-jail token) to one or more projects, add `project` or `projects` to its `tokens:` entry in `config.yaml`. Unscoped entries keep full hub access; scoped entries reject `X-Actor` values outside their bound project(s) with `403 Forbidden` (defaulting `X-Actor` to `project:<slug>/agent` when omitted on a single-project token) and restrict project mutations, `/v1/attention`, and `/v1/events` (`watch`) reads to the bound project(s). Set `allow_cross_project_file: true` (default `false`) on a project-bound entry to allow `POST /v1/tickets` (`flapboard file`) into other adopted projects, sidings, or `inbox` (still subject to `allow_projects` and `X-Actor` enforcement) while keeping all read, search, list, and other write endpoints isolated:

```yaml
tokens:
  - name: default
    file: token
  - name: beacon-jail
    file: beacon.token
    project: beacon-cli
    allow_cross_project_file: true
  - name: shared-jail
    value: fb_example_multi
    projects: [beacon-cli, orbit-ui]
```

### 2. Wire into `yolo-jail` workspaces (pack)

This repository is a `yolo-jail` pack ([`pack.toml`](pack.toml), [`briefing/flapboard.md`](briefing/flapboard.md), [`skills/flapboard/SKILL.md`](skills/flapboard/SKILL.md)) using `via = "pack"`, so `yolo-jail` builds `flapboard` in a sealed build (no host binary required, works for both local and remote hubs):

```bash
yolo pack add git+https://github.com/mschulkind-oss/flapboard?ref=v0.1.0
# Or against a local git checkout:
yolo pack add git+file:///path/to/flapboard?ref=main
```

To test uncommitted local edits in jails, point `yolo-jail` at your working checkout in `~/.config/yolo-jail/config.toml`:

```toml
[programs.overrides.flapboard]
path = "~/code/flapboard"
```

The pack also ships a `yolo-jail` `[http_proxy]` loophole ([`loopholes/flapboard/loophole.toml`](loopholes/flapboard/loophole.toml)) wired into [`pack.toml`](pack.toml) to inject `FLAPBOARD_URL` and a per-jail `FLAPBOARD_TOKEN` (`caller_token = true`) without exposing `~/.config/flapboard/token` or injecting `X-Scope-Project` (so cross-workspace ticketing stays unrestricted). By default it proxies to `http://127.0.0.1:8311` with `~/.config/flapboard/token`.

### 3. Adopt projects, file, route, comment, and watch

```bash
export FLAPBOARD_URL=http://127.0.0.1:8311
export FLAPBOARD_TOKEN="$(cat ~/.config/flapboard/token)"
export FLAPBOARD_ACTOR="project:consumer/agent"

# Self-adopt a project with searchable metadata and discover projects
flapboard adopt beacon-cli --name "Beacon CLI" --description "Developer CLI for local workflows" \
  --repo github.com/example/beacon-cli --keyword cli --keyword dx --meta lang=go
flapboard projects --query "cli go"
flapboard projects update beacon-cli --add-keyword workflows

# File into an adopted project
flapboard file --project beacon-cli --kind bug \
  --title "SSE reconnect drops buffered events" \
  --body "Steps to reproduce..." \
  --label repro-attached \
  --context source_repo=orbit-ui

# Or omit --project to file into the built-in inbox holding queue, then route later
flapboard file --kind bug --title "Audio device busy on wake"
flapboard move INBOX-1 --to beacon-cli   # Assigns BEACON-CLI-2 and keeps INBOX-1 as an alias

flapboard search "SSE reconnect" --project beacon-cli
flapboard show BEACON-CLI-1
flapboard comment BEACON-CLI-1 --body "Confirmed on v0.4.2"
flapboard comment BEACON-CLI-1 --reply-to c1 --body "Can you share the stack trace?"
flapboard comment resolve BEACON-CLI-1 c2
flapboard comment reopen BEACON-CLI-1 c2
flapboard show BEACON-CLI-1 --thread c1
flapboard update BEACON-CLI-1 --status triaged --priority high --as project:beacon-cli/agent
flapboard watch --project beacon-cli --status open --json
```

### 4. Maintenance & recovery

```bash
flapboard reindex   # Rebuild SQLite + FTS5 from canonical Markdown files
flapboard doctor    # Verify config, store, token permissions, and SQLite/FTS5 health
```

### 5. Optional Web UI read authentication (`web_auth`)

By default, the embedded read-only Web UI requires no authentication so local loopback setups work out of the box. To require read authentication on Web UI routes (`/`, `/tickets/{id}`, `/surveys`, `/sidings`, `/external`, and `/ui/events`), enable `web_auth` in `~/.config/flapboard/config.yaml`:

```yaml
web_auth:
  enabled: true
  cookie_name: flapboard_web_token   # optional (default: flapboard_web_token)
  trust_tailscale_header: false      # optional: trust Tailscale-User-Login from a Tailscale proxy
  tailscale_allowed_users:           # optional allowlist when trust_tailscale_header is true
    - alice@example.com
```

When `web_auth.enabled` is `true`, unauthenticated page requests redirect to `/login` (and `/ui/events` or JSON requests return `401 Unauthorized`). Two authentication modes are supported:

- **Bearer token / login cookie:** Pass `Authorization: Bearer <token>` on requests, or submit a configured token at `/login` to receive an `HttpOnly`, `SameSite=Strict` login cookie (`POST /logout` clears it).
- **Trusted Tailscale identity header:** When `trust_tailscale_header: true` is explicitly enabled (for example, behind Tailscale Serve), a non-empty `Tailscale-User-Login` header authenticates the request. If `tailscale_allowed_users` is non-empty, the header must match one of the listed users.

## Development

```bash
just dev       # Live-reload server + disk-reloaded web UI templates (air)
just check     # Format, lint, and run all tests
just check-ci  # Read-only CI gate (gofmt check, go vet, staticcheck, go test)
```

## License

Apache-2.0. See [LICENSE](LICENSE).

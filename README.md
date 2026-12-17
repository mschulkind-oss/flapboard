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

To move a live hub from the shared `hub:default` token to per-project principals, follow the [per-project auth migration guide](docs/reference/per-project-auth-migration.md).

### 2. Wire into `yolo-jail` workspaces (pack)

This repository is a `yolo-jail` pack ([`pack.toml`](pack.toml), [`briefing/flapboard.md`](briefing/flapboard.md), [`skills/flapboard/SKILL.md`](skills/flapboard/SKILL.md)) using `via = "pack"`, so `yolo-jail` builds `flapboard` in a sealed build (no host binary required, works for both local and remote hubs). Select a full commit SHA verified with your launcher, rather than following a moving branch:

```bash
# Set FLAPBOARD_PACK_REV to the verified full commit SHA before running this.
yolo pack add --git https://github.com/mschulkind-oss/flapboard --ref "${FLAPBOARD_PACK_REV:?set a verified pack revision}"
```

For development, you can instead put the checkout at `~/.config/yolo-jail/packs/flapboard` and run `yolo pack add local/flapboard`. Use `local/flapboard` as the handle in both configuration examples below.

To test uncommitted local edits to the CLI with the GitHub pack, point `yolo-jail` at your working checkout in `~/.config/yolo-jail/config.toml`:

```toml
[programs.overrides.flapboard]
path = "~/code/flapboard"
```

**Upgrade the launcher before switching packs.** This [proxy manifest](loopholes/flapboard/loophole.toml) requires a `yolo-jail` build that supports `[http_proxy.client_env]`. Run `yolo pack lint .` in a clean checkout of the proposed revision first. If it reports an unknown key, keep your current pack pinned until you upgrade. The pack builds the client; it does not install or start the hub.

For the GitHub pack, configure the upstream hub in the host's `~/.config/yolo-jail/config.toml`. Both settings are required, not defaults. Use the selected pack handle shown by `yolo pack ls` in both examples below if it differs. This example makes the grant available on request:

```toml
[allow."mschulkind-oss/flapboard"]
url = "http://127.0.0.1:8311"
token_file = "~/.config/flapboard/token"
on_request = ["read"]
```

Set the same values from a host terminal with user scope. For a single machine where the hub listens on loopback:

```bash
yolo config set 'allow."mschulkind-oss/flapboard".url' '"http://127.0.0.1:8311"' --user
yolo config set 'allow."mschulkind-oss/flapboard".token_file' '"~/.config/flapboard/token"' --user
```

For a remote hub, set `url` to the same upstream URL used by `client_url` in `~/.config/flapboard/config.yaml`:

```bash
yolo config set 'allow."mschulkind-oss/flapboard".url' '"https://flapboard.tailnet.ts.net:8443"' --user
yolo config set 'allow."mschulkind-oss/flapboard".token_file' '"~/.config/flapboard/token"' --user
```

Use a host-owned regular token file with mode `0600`. The grant name `read` provides access to the service; it does **not** restrict HTTP methods by itself. For a read-only client, also set `allowed_methods = ["GET", "HEAD"]` in that table. Otherwise the proxy permits writes subject to hub permissions.

The user ceiling above does not activate the service. Request the grant in the workspace's [`yolo-jail.toml`](yolo-jail.toml) and approve the configuration through the launcher's approval flow:

```toml
[requests."mschulkind-oss/flapboard"]
read = true
```

When granted and running, the proxy supplies `FLAPBOARD_URL` and `FLAPBOARD_TOKEN` to confined shells and agents. The token authenticates the caller to the local proxy; only the host uses the hub token. Leave `FLAPBOARD_AUTH` unset: `proxy` mode omits the required caller token. Host sessions use their normal client configuration.

If `yolo` warns about `Shadowed FLAPBOARD_URL`, remove hand-set `FLAPBOARD_URL` and `FLAPBOARD_TOKEN_FILE` overrides so the jail uses the local proxy. Remove their `export` lines from shell dotfiles such as `~/.bashrc`, `~/.zshrc`, or `~/.profile`, and remove matching assignments from yolo `env` config (including `[env.set]`, setup-specific `env` tables, and dotenv files). Then start a new shell or jail; `unset` alone is temporary when a dotfile or yolo config sets the variable again.

Before retiring a direct connection, test a fresh, isolated workspace with the grant approved, no legacy URL or token overrides, and no token mount. Run `flapboard doctor --client` and `flapboard projects --query flapboard` from both the shell and the agent. Confirm the proxy started; a working direct connection alone does not verify it.

### 3. Adopt projects, file, route, comment, and watch

```bash
# Use the host's configured client or the connection supplied by the pack.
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

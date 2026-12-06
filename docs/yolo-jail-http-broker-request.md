# Request for `yolo-jail`: Generic HTTP/SSE Auth-Proxy Loophole (and Custom Loophole Contract)

## Context

`flapboard` (and similar host or remote HTTP/SSE tools) needs jails to call an HTTP+SSE API without exposing the real bearer token to the jail or requiring manual `forward_host_ports` / `reads-host` token mounts.

`yolo-jail` already provides the right primitives:
- `[[program]]` with `via = "pack"` + `[programs.overrides.<bin>]` cleanly delivers the CLI binary (local, remote, or dev checkout) without mounting a host binary.
- `[[loophole]]` (`loopback-tls`) provides per-jail `0600` endpoint files (`/run/yolo-services/<name>.endpoint`) and `YOLO_SERVICE_<NAME>_ENDPOINT`.

## What We Need

### Option A (Preferred): Built-in generic HTTP/SSE credential-injecting loophole

Allow a pack's `loophole.toml` to declare a declarative HTTP/SSE reverse-proxy loophole handled by `yolo-jail` itself, so every HTTP tool does not have to re-implement `loopback-tls` listener/cert-pinning boilerplate:

- **User-scope settings** (under `[allow.<pack>]`):
  - `url` (string, e.g. `http://127.0.0.1:8310` for local host or `https://flapboard.example.ts.net` for a remote hub)
  - `token_file` (host-only path, e.g. `~/.config/flapboard/token`, read strictly on the host)
- **Host-side header injection (never controlled by the jail):**
  - `Authorization: Bearer <token from token_file>`
  - Optional workspace-derived identity header (e.g. `X-Actor: project:<workspace>/agent`)
  - Optional grant-derived scope header (e.g. `X-Scope-Project: <project>`)
- **Streaming support:** Flush SSE responses (`Content-Type: text/event-stream`) without response buffering and respect client disconnect cancellation.
- **Jail side:** Expose the standard `YOLO_SERVICE_<NAME>_ENDPOINT` (`loopback-tls` endpoint file) — or a local loopback HTTP proxy inside the jail if the CLI does not speak the endpoint file format directly.

### Option B (Fallback): Documented `loophole.toml` + `loopback-tls` host-daemon contract

If custom Go daemons should implement the loophole directly (e.g. `flapboard broker`), document the exact contract in `yolo config-ref`:
1. Required/supported keys in `loophole.toml` (`host_daemon`, `[[grants]]`, settings schema).
2. Exact argv / environment variables passed to `host_daemon` (workspace name, resolved settings file path, grants file path, endpoint output file path).
3. Exact 1-line `.endpoint` file serialization format (listener address, pinned certificate encoding, per-jail bearer token) so Go clients inside jails can parse `YOLO_SERVICE_<NAME>_ENDPOINT` cleanly.

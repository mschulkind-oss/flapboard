---
title: "Scoped Docs & Roadmaps: Named Human Consumers and Bounded Cross-Hub Bridges"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: e9384a7
covers:
  - internal/config/config.go
  - internal/model/model.go
  - internal/policy/policy.go
  - internal/store/bridge_outbox.go
  - internal/hub/bridge.go
  - internal/hub/bridge_sync.go
  - internal/server/human_auth.go
  - internal/server/bridge_api.go
  - internal/server/policy_api.go
  - internal/server/server.go
  - internal/web/embed.go
  - frontend/src/pages/OutboxPage.tsx
tags: [consumers, human-auth, bridges, outbox, cross-hub]
summary: "How single-operator Flapboard hubs grant non-admin browser read access to named human consumers via v2 session cookies and synchronize allowlisted tickets across peer hubs via bounded HTTP bridges and dual-side outbox gates."
---

# Scoped Docs & Roadmaps: Named Human Consumers and Bounded Cross-Hub Bridges

**Status:** Verified 2026-12-20 against `e9384a7`.

Every Flapboard hub has one host administrator, yet two common scenarios extend access beyond that administrator without turning Flapboard into a multi-tenant server or an open federation mesh: named human consumers sharing the Web UI read view on a family or team hub, and explicit administrator-configured bridges mirroring allowlisted projects across two separate hubs over HTTP.

## Named Human Consumers (`web_auth.consumers`)

Named human consumers let another person (for example, `human:hayley` on a family hub) view boards, tickets, roadmaps, and outbox status in a browser without gaining host-admin approval authority or CLI sync rights.

- **Configuration:** Configured in `config.yaml` under `web_auth.consumers` (`ConsumerConfig` with required normalized slug `name` without dots, optional `projects` allowlist, and optional `boundaries` allowlist).
- **One-time browser minting and `v1` vs. `v2` cookies:** The host administrator mints a single-use short-lived link via `POST /v1/auth/human-code?principal=<name>` (accepting `<name>` or `human:<name>`, validated against `web_auth.consumers`; unknown names return `404 unknown_principal`, invalid names `400 invalid_principal`). Redeeming `GET /auth/human?code=...` sets an HMAC-SHA256 cookie signed with `human.token`:
  - Host admin sessions keep the existing `v1.<unix>.<hmac>` format.
  - Consumer sessions use the additive `v2.<unix>.<name>.<hmac>` format.
  - Verification checks that `<name>` still exists in `web_auth.consumers`, so removing a consumer revokes active browser sessions immediately without rotating `human.token`. Session refresh on protected routes re-signs the caller's existing identity and never promotes `v2` to `v1`.
- **Privilege separation (`Principal.IsHuman` vs. `PrincipalConsumer`):** `Principal.IsHuman` strictly represents host-administrator approval authority (`EffectRequireHuman`). Only a `v1` cookie yields `policy.HumanPrincipal()` (`Kind: PrincipalHuman`, `IsHuman: true`) and satisfies `hasAdminHumanSession` — required by `requireHumanApproval` on every `/ui/outbox/...` approve/reject/gate POST, `/ui/roadmap/.../approve`, `/ui/github/enable`, `POST /v1/tickets/{id}/upstream`, and the UI's approval-unlock state. A `v2` cookie satisfies `hasValidHumanSession` for Web UI read routes and read-only `/v1` routes, resolving to `policy.ConsumerHumanPrincipal` (`ID: "human:<name>"`, `Kind: PrincipalConsumer`, `IsHuman: false`).
- **Consumer read scope:** `PrincipalConsumer` is excluded from `isHubLevelPrincipal` (denied `roadmap:sync`, `doc:sync`, `bridge:sync`, and all `require_human` gates). When both `projects` and `boundaries` are empty, the consumer reads hub projects subject to explicit `forbid` rules; when either is configured, `webReadContext`/`apiReadContext` binds an explicit non-nil project allowlist that fails closed when zero projects match.

## Bounded Cross-Hub Bridges (`bridges`)

Two separate hubs connect only when an administrator configures a named bridge (`BridgeConfig` in `config.yaml`) and a matching `kind: bridge` bearer token (`PrincipalBridge`, `ID: "bridge:<name>"`, `IsHuman: false`):

- **Configuration and fail-closed defaults:** Each bridge declares a unique `name`, `http`/`https` `remote_url`, bearer credential (`token` or relative `token_file` resolved against `config.yaml`'s directory by `config.Load`), `direction` (`push`, `pull`, or `bidirectional`), `trust_mode` (`cross_trust` or `same_trust`), non-empty local `projects` allowlist, optional `project_map` (`local -> remote`), optional `visibilities` (subset of `public` and `peers`; `private` is rejected at validation), optional `tags` filter (case-insensitive match against `Labels`, `Topics`, or resolved `audienceTags`), and optional positive `poll_interval`.
- **HTTP transport and receiver-authoritative trust:** `BridgeTransport` (`Sync`, `Export`) and `HTTPBridgeTransport` communicate via `POST /v1/bridges/{name}/sync` and `GET /v1/bridges/{name}/export?project=<remote>[&since=<RFC3339>]` with bearer auth. Every route enforces `ActionBridgeSync` (plus `ActionProjectDiscover` and `ActionTicketRead` on export) and the local `BridgeConfig` allowlist; export never emits `private` tickets or `Draft: true` surveys. Receiving hubs never trust a sender-asserted `trust_mode` and evaluate solely from their own local `BridgeConfig`, failing closed to `cross_trust`.
- **Identity, comments, conflicts, and loop prevention:**
  - Each hub retains its own sequential `<PROJECT>-<N>` ticket IDs. Destination tickets bind to origin tickets via `ExternalRef{Adapter: "bridge:<name>", Kind: "ticket", Key: "<remote_project>/<remote_ticket_id>"}`, `Provenance: "bridge:<name>"`, and `SourceRef: "bridge:<name>:<remote_ticket_id>"` (`Hub.UpsertExternalTicket`).
  - Conflict handling is local-wins on mutable ticket fields (`title`, `body`, `status`, `labels`, local notes preserved while `ExternalRef.State` and `SyncedAt` refresh).
  - Comments deduplicate via `Comment.ExternalID = "bridge:<name>:<source_ticket_id>/<source_comment_id>"` (`Hub.ImportExternalComment`). `cross_trust` bridges export only `visibility == "public"` comments; `same_trust` bridges export `public` and `internal` comments unless `sensitivity == "private"`.
  - Locally held bridged tickets (`ExternalRef.Adapter == "bridge:<name>"`) are never re-exported as new tickets over `bridge:<name>`. Newly authored local eligible comments reply back with `origin_ticket_id` and attach idempotently on the origin ticket.

## Dual-Side `cross_trust` Outbox Gating and Background `BridgeSyncer`

```mermaid
flowchart LR
    local["Source Hub (push)"] -->|"same_trust"| post["POST /v1/bridges/{name}/sync"]
    local -->|"cross_trust"| bo["Source /outbox<br/>(.bridge_outbox/BO-N.yaml)"]
    bo -->|"source host admin approve"| post
    post -->|"same_trust on receiver"| admit["Auto-admit (trust: peer)"]
    post -->|"cross_trust or unconfigured on receiver"| gate1["Destination /outbox<br/>(Gate 1 quarantined)"]
    gate1 -->|"dest host admin admit"| admit2["Admitted local ticket"]
```

- **Direction and dual-side `/outbox` ownership:**
  - **`push`:** `same_trust` sends immediately over HTTP; `cross_trust` stages each outbound payload canonically under `<store>/.bridge_outbox/BO-<N>.yaml` (`model.BridgeOutboxItem`, deduplicated by payload SHA-256, zero SQLite schema changes) in the **source hub's `/outbox`**. Zero bytes leave the source hub until the source host administrator approves via `POST /ui/outbox/bridge/{id}/approve` (or `/v1/ui/outbox/bridge/{id}/approve`), which executes the push and records `published` or retryable `failed` (re-validating against current allowlists), or rejects via `/reject`. `OutboxPage` (`frontend/src/pages/OutboxPage.tsx`) displays pending and failed items and unlocks actions only for host-admin sessions on writable hubs.
  - **`pull` (and received pushes):** `same_trust` auto-admits (`trust: peer`, non-quarantined); `cross_trust` imports into the **destination hub's `/outbox`** as Gate 1 quarantined tickets (`trust: untrusted`, `lifecycle_state: quarantined`) for the destination host administrator to Admit or Decline.
  - **`bidirectional`:** Executes `pull` then `push` in one `BridgeSync` invocation.
- **Background synchronization (`Hub.BridgeSyncer`):** Started automatically on writable hubs when at least one bridge is configured. Runs once at startup, periodically on each bridge's `poll_interval`, and after a short debounce following allowlisted local ticket/comment mutations authored by non-bridge actors, serializing per bridge so runs never overlap.

> [!WARNING]
> **Never widen `hasAdminHumanSession` to accept `v2` consumer cookies or accept a sender's `trust_mode` on `POST /v1/bridges/{name}/sync`.** Both boundaries enforce fail-closed human approval authority across hubs.

## What This Part Is Not

- Not multi-user RBAC or self-service signup: consumers are statically configured by the hub administrator in `config.yaml` and cannot mint codes or approve outbox gates.
- Not transitive or global federation: a bridge replicates only its explicitly allowlisted local projects, non-private visibilities, and optional tags between two paired hubs.

## What a Designer Can Change Here

- Add or remove consumers in `web_auth.consumers` (live session revocation takes effect immediately) or adjust per-bridge `poll_interval`, `visibilities`, and `tags` in `config.yaml`.
- Swap `BridgeTransport` via `Hub.SetBridgeTransport` in tests or future non-HTTP transports without altering bridge policy or outbox gating.

## Current Values

Verified at `e9384a7`.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Human session cookie name & formats | `flapboard_human_session`; `v1.<unix>.<hmac>` (admin), `v2.<unix>.<name>.<hmac>` (consumer) | `signHumanSessionCookie`, `signConsumerSessionCookie` (`internal/server`) |
| Human cookie TTL & flags | `400d` (`34560000s`); `Path=/`, `HttpOnly`, `SameSite=Strict`, `Secure` on TLS/`X-Forwarded-Proto=https` | `signHumanSessionCookie`, `verifyHumanSessionValue` (`internal/server`) |
| One-time human-code TTL | `2m` (`32`-byte random hex, in-memory, single-use) | `handleCreateHumanCode` (`internal/server`) |
| Host human token file | `<dir-of-config.yaml>/human.token` (`32` random bytes hex, file `0600`, dir `0700`) | `HumanTokenPath`, `EnsureHumanToken` (`internal/config`) |
| Bridge direction / trust defaults | `direction: push`, `trust_mode: cross_trust` | `NormalizeBridges` (`internal/config`) |
| Bridge visibility defaults | `same_trust`: `[public, peers]`; `cross_trust`: `[public]` (`private` rejected) | `NormalizeBridges` (`internal/config`) |
| Bridge poll, debounce, & HTTP timeout | Poll default `60s`, mutation debounce `500ms`, HTTP client timeout `30s` | `EffectivePollInterval` (`internal/config`), `BridgeSyncer` & `HTTPBridgeTransport` (`internal/hub`) |
| Canonical bridge outbox path & statuses | `<store>/.bridge_outbox/BO-<N>.yaml` (dir `0755`, file `0644`); `pending`, `published`, `failed`, `rejected` (dedup by payload SHA-256) | `CreateBridgeOutboxItem` (`internal/store`), `BridgeOutboxItem` (`internal/model`) |

## Where the Code Lives

| Component | Package & Key Symbols |
| :--- | :--- |
| Consumer & bridge configuration | `internal/config` (`WebAuthConfig`, `ConsumerConfig`, `NormalizeConsumers`, `BridgeConfig`, `NormalizeBridges`, `EffectivePollInterval`) |
| Bridge models & policy principals | `internal/model` (`BridgeSyncPayload`, `BridgeOutboxItem`), `internal/policy` (`PrincipalConsumer`, `PrincipalBridge`, `ConsumerHumanPrincipal`, `ActionBridgeSync`) |
| Canonical bridge outbox store | `internal/store` (`CreateBridgeOutboxItem`, `GetBridgeOutboxItem`, `ListBridgeOutboxItems`, `UpdateBridgeOutboxItem`) |
| Bridge coordinator, transport, & syncer | `internal/hub` (`BridgeTransport`, `HTTPBridgeTransport`, `BridgeSync`, `ExportBridgePayload`, `ApplyBridgePayload`, `ApproveBridgeOutboxItem`, `BridgeSyncer`) |
| Human auth, bridge API, & Outbox SPA | `internal/server` (`hasValidHumanSession`, `hasAdminHumanSession`, `handleBridgeSync`, `handleBridgeExport`, `handleWebOutboxBridgeApprove`), `internal/web` (`OutboxData.BridgeOutboxItems`), `frontend/src/pages/OutboxPage.tsx` |

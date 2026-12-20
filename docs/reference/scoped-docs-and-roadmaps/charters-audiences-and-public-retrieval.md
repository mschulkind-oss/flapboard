---
title: "Scoped Docs & Roadmaps: Charters, Audience Versions, and Public GitHub Retrieval"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: e9384a7
covers:
  - internal/model/model.go
  - internal/store/sharing.go
  - internal/store/snapshots.go
  - internal/hub/roadmap.go
  - internal/hub/public_roadmap.go
  - internal/sync/github/github.go
  - internal/server/roadmap_api.go
  - internal/server/policy_api.go
  - internal/cli/charter.go
  - internal/cli/roadmap_version.go
  - internal/cli/roadmap.go
tags: [sharing, charter, audiences, public-roadmap, verification, withdrawal]
summary: "How Flapboard manages read-only sharing.yaml configuration, independent charters, approved audience roadmap versions, and unauthenticated public GitHub retrieval with snapshot-bound verification and fail-closed withdrawal."
---

# Scoped Docs & Roadmaps: Charters, Audience Versions, and Public GitHub Retrieval

**Status:** Verified 2026-12-20 against `e9384a7`.

Projects share scope statements and curated roadmaps outside their default compartment boundary through `<store>/<project>/sharing.yaml`, a hub-admin-edited sidecar that Flapboard binaries never overwrite. It governs three coupled capabilities: independent charters (`charter.json`), precomputed approved roadmap versions per named audience (`snapshots/audiences/<name>/`), and opt-in unauthenticated GitHub retrieval of public roadmaps with snapshot-bound verification and automatic fail-closed withdrawal. For operator commands and pre-`tg-5`/pre-`tg-6` rollback runbooks, see [`../roadmap-sharing.md`](../roadmap-sharing.md).

## Read-Only `sharing.yaml` and Provenance

Keeping sharing configuration separate from `project.yaml` ensures older binaries rolling back `UpdateProject` can never erase audience restrictions.

- **Missing vs. unparseable:** A missing `sharing.yaml` preserves legacy project behavior. An unparseable `sharing.yaml` (`store.ErrSharingInvalid`) fails closed: no charter is served, every non-owner receives a public-only unavailable audience view, and the owner listing reports `sharing_errors`.
- **Effective repositories & roadmap source:** Effective repositories are `project.yaml` `repo` followed by `sharing.yaml` `repositories` (normalized and deduplicated). Effective roadmap source is `roadmap_source` when it names an effective repository, else `repo`, else the sole effective repository. An invalid non-empty `roadmap_source` yields no roadmap source and reports `roadmap_source_invalid` without marking `sharing.yaml` unparseable.
- **Sync provenance check:** `RoadmapSnapshot` accepts optional `source_repo` and `source_revision` excluded from `content_hash`. When a sync sends a non-empty raw `source_repo` (including whitespace), the hub verifies it against the effective roadmap source and refuses mismatches with `409 roadmap_source_mismatch`. Omitting `--repo` keeps legacy syncs working unchanged; repository links are provenance, never authorization.
- **Two audience fields:** `charter.audience` holds audience *tags* matching `Resource.AudienceTags`; `roadmap_audiences[].principals` holds principal *selectors* evaluated by `Engine.PrincipalMatchesSelectors`. Malformed or duplicate audience names still match their principals but are never servable (`audience_errors`), so misconfiguration can only narrow disclosure.

## Independent Charters

A charter (`<store>/<project>/snapshots/charter.json`) explains what work belongs to a project.

- **Hash framing & validation:** `Charter.ContentHash` hashes `title + "\x00" + body` with SHA-256 (`sha256:<hex>`). `Charter.Validate` rejects NUL bytes in `title` (`ErrCharterTitleNUL`) and empty bodies with `400 invalid_charter`, preventing title/body boundary collisions.
- **Publish & read:** `PUT /v1/projects/{slug}/charter` uses `authorizeSync(doc:sync)` (identical hashes return `200 OK` no-op); disclosure comes solely from `sharing.yaml` `charter.visibility` and `charter.audience`. `GET /v1/projects/{slug}/charter` checks only `charter:read` without requiring `project:discover`, `roadmap:read`, or `ticket:read`, and returns only charter fields (shared `404` when absent or denied).

## Approved Audience Versions and View Selection

Each configured audience stores four independent canonical JSON files under `<store>/<project>/snapshots/audiences/<name>/` with no SQLite schema dependency (`flapboard reindex` preserves them untouched):

- **`pending.json`:** Published snapshot awaiting host-admin approval (`POST /v1/projects/{slug}/roadmap/versions/{audience}`, requiring both `authorizeSync(roadmap:sync)` and `policy.IsOwnerPrincipal`).
- **`approved.json`:** Promoted by the host administrator (`v1` human session + CSRF) via `POST /ui/roadmap/{slug}/versions/{audience}/approve` (checking pending `content_hash` -> `409 stale_version` on race), or written directly with `basis: maintainer_updates` when the administrator set `maintainer_updates: true` in `sharing.yaml`.
- **`verification.json`:** Written by `POST /v1/projects/{slug}/roadmap/verification` (owner-only), strictly bound to the current approved `content_hash` (`409 stale_version` or `409 no_approved_version` otherwise). Replacing `approved.json` leaves older records as `superseded` so stale `verified` or `failed` checks never apply to replacement content.
- **`review.json`:** Coalesces `source_changed` (on hash-changing source sync) and `refresh_requested` (`POST …/versions/{audience}/refresh`, callable by owners or the caller's first matched audience) into one review duty cleared on the next publish. Elapsed time never marks a version stale.

For each request, `readGate.roadmapViewFor` selects one view per `(principal, project)`:

1. **Owner principal (`policy.IsOwnerPrincipal`):** Unchanged source view.
2. **First matching audience in `sharing.yaml` order:** Audience view — policy-readable `public` source entries plus `approved.json` entries when servable (`approval.content_hash == publication.content_hash` and no bound `failed` verification). View `state` is `served`, `unavailable`, or `verification_failed`. Audience entries are display-only (no `source_ref`; materialize/watch/comment/`depends_on` return `404`).
3. **No match:** Existing per-entry policy-filtered source view.

> [!WARNING]
> **Audience-safe metadata allowlist:** Audience views never expose source snapshot fingerprints, source revisions, `published_by`, `approved_by`, `basis`, or verification `reason`. Top-level `content_hash` hashes only the projected `entries` slice (`""` when empty), top-level `synced_at` is the served version's `published_at` (zero time otherwise), public source entries zero their `synced_at`, and `view.{publication,approval,verification}` emit only allowlisted timestamp/hash/status fields.

## Public GitHub Retrieval and Fail-Closed Withdrawal

Opting in via `sharing.yaml` `public_roadmap` (`enabled: true`, `retrieve: true`, optional `path`, optional `ref`) enables checkout-free unauthenticated retrieval from public GitHub repositories via `Hub.RetrievePublicRoadmap`:

- **Single unauthenticated request (`HTTPPublicRoadmapFetcher`):** Calls GitHub's Contents API (`GET /repos/{owner}/{repo}/contents/{path}[?ref={ref}]`) with zero credentials, zero `gh` CLI, and same-host-only redirects — verifying public access and fetching content in one call. Decoded Markdown parses through shared `model.ParseRoadmapMarkdown`, marks entries `public`, sets `PublicRetrieved: true`, and persists via `syncRoadmapLocked` without touching local disk, `docs.json`, or `audiences/`.
- **Conditional `If-None-Match` and `304` reconciliation (`reconcileNotModifiedLocked`):** Sends an ETag only when the in-memory cache, persisted `verified` `roadmap.verification.json`, canonical `snapshots/roadmap.json` (`public_retrieved: true`), and SQLite index hash all agree on `(source, path, ref, contentHash)`. On `304`, reloads state under `roadmapMu` in strict order: unreadable verification record -> fail closed; concurrent manual `failed` revocation -> preserve unconditionally without retrying; concurrent opt-out -> `ErrPublicRoadmapNotEnabled`; newly invalid config -> persist `failed`; changed `(source, path, ref)` or snapshot/record mismatch -> one unconditional `GET`; all match -> stamp fresh `verified_at` as a zero-rewrite no-op. A `304` without `If-None-Match` fails closed without retrying.
- **Polling & coalescing:** Concurrent retrievals per project coalesce via singleflight outside `roadmapMu`. Background polling reuses `internal/sync/github`'s existing `Syncer.runDue` loop and per-project `adaptiveInterval` (both for GitHub-synced and roadmap-only projects) with zero new scheduler; on-demand retrieval uses `POST /v1/projects/{slug}/roadmap/retrieve` (`flapboard roadmap sync --retrieve`).
- **Snapshot-bound `Verified` & fail-closed `Withdrawn` (`Hub.PublicRoadmapState`):** Non-owners lose all public roadmap entries, `kind: roadmap` tickets, counts, search hits, and roadmap events whenever an opted-in project is unverified, drifted in hash or `(source, path, ref)`, explicitly opted out (`enabled: false` or block removed after public retrieval/management), or has a `failed`/unreadable verification or snapshot record. Failures persist `status: "failed"` without wiping `roadmap.json` or churning materialized tickets. Separate approved audience overlays, private docs, and legacy non-opted-in projects remain untouched.

## What This Part Is Not

- Not an automated text generator or separate polling daemon: audience versions are authored externally, and public retrieval shares `Syncer.runDue`.
- Not a substitute for rollback policy rules: pre-`tg-5` and pre-`tg-6` hubs ignore `sharing.yaml`; follow [`../roadmap-sharing.md`](../roadmap-sharing.md) before rolling back binaries.
- Not search-ranking or event-sequence projection, which live in [`audience-isolation-search-and-events.md`](./audience-isolation-search-and-events.md).

## What a Designer Can Change Here

- Adjust the `HTTPPublicRoadmapFetcher` timeout, redirect limit, or transport host for GitHub Enterprise environments.
- Extend `sharing.yaml` audience selectors (shared automatically via `Engine.PrincipalMatchesSelectors`) or add new audience-safe allowlist fields on `GET /v1/projects/{slug}/roadmap`.

## Current Values

Verified at `e9384a7`.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Sharing sidecar & snapshot paths | `<store>/<project>/sharing.yaml`; `snapshots/charter.json`, `roadmap.verification.json`, `audiences/<name>/{pending,approved,verification,review}.json` | `SharingFileName`, `SaveCharter`, `SaveSourceVerification` (`internal/store`) |
| Public fetch timeout & redirects | `30s` HTTP timeout (`dial 30s`, `TLS 10s`, `headers 30s`, `idle 90s`); max `3` same-host `http`/`https` redirects | `publicRoadmapTimeout`, `publicRoadmapMaxRedirects` (`internal/hub`) |
| Public fetch GitHub API & caps | `https://api.github.com`, `X-GitHub-Api-Version: 2022-11-28`, `User-Agent: flapboard`; raw response cap `2 MiB`, decoded Markdown cap `1 MiB` | `HTTPPublicRoadmapFetcher` (`internal/hub`) |
| Background poll base interval | `60s` (`DefaultGitHubOrgPollInterval`) with quiet `adaptiveInterval` backoff (`Syncer` tick `1s`) | `Syncer.runDue` (`internal/sync/github`) |
| Sharing HTTP error codes | `400 invalid_charter`, `400 invalid_verification`, `409 roadmap_source_mismatch`, `409 stale_version`, `409 no_approved_version`, `409 audience_invalid`, `409 public_roadmap_not_enabled`, `502 public_roadmap_verification_failed` | `internal/server` (`handlePublishCharter`, `handleRetrievePublicRoadmap`, etc.) |
| CLI verbs | `flapboard charter <show\|publish>`, `flapboard roadmap-version <list\|publish\|request-refresh\|verify>`, `flapboard roadmap sync --retrieve` | `internal/cli` (`cmdCharter`, `cmdRoadmapVersion`, `cmdRoadmapSync`) |

## Where the Code Lives

| Component | Package & Key Symbols |
| :--- | :--- |
| Sharing, charter, & audience models | `internal/model` (`SharingConfig`, `SharingPublicRoadmap`, `Charter`, `AudienceVersion`, `RoadmapVerificationRecord`, `RoadmapReview`) |
| Read-only sidecar & atomic JSON store | `internal/store` (`LoadSharing`, `ErrSharingInvalid`, `SaveCharter`, `SaveSourceVerification`, audience record helpers) |
| Charter, audience, & public retrieval | `internal/hub` (`PublishCharter`, `PublishAudienceVersion`, `ApproveAudienceVersion`, `RecordRoadmapVerification`, `HTTPPublicRoadmapFetcher`, `RetrievePublicRoadmap`, `PublicRoadmapState`) |
| Background public polling | `internal/sync/github` (`Syncer.SyncProject`, `Syncer.runDue`) |
| HTTP routes & CLI verbs | `internal/server` (`handleGetCharter`, `handlePublishCharter`, `handleRetrievePublicRoadmap`, `handleListRoadmapVersions`, `handleApproveAudienceVersion`), `internal/cli` (`cmdCharter`, `cmdRoadmapVersion`) |

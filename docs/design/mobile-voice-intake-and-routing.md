---
title: "Mobile voice intake and trust-fed routing via an Android companion app"
status: accepted
stage: DECIDED
updated: 2026-12-26
summary: "Defines the universal single-operator mobile voice-intake workflow, a phased native Android companion app in android/, durable offline queueing with in-app follow-up chat, an external router contract, configurable trust/provenance policy, and a future UnifiedPush wake-only notification seam. All architecture and toolchain decisions (MVI-D1–MVI-D8) are settled."
next: "Restart or rebuild the workspace jail to apply MVI-D8, verify Java 17 / Android SDK 35 at runtime, then execute the accepted Phase 1 tasks in mobile-voice-intake-and-routing-plan.md."
depends-on:
  - human-gated-dag-and-bridge.md
  - ../reference/policy-and-external-lifecycle.md
design-audit:
  open-oqs: []
---

# Mobile voice intake and trust-fed routing via an Android companion app

**Status:** 2026-12-26. Settled (`MVI-D1`–`MVI-D8`). The initial Phase 1 Android scaffold (`183cd86`) and additive per-token provenance/trust wiring (`044bb79`) are present. `yolo-jail.toml` and `mise.toml` now provision JDK 17 + Android SDK (`MVI-D8`) for the remaining Phase 1 hardening tasks in the [companion plan](mobile-voice-intake-and-routing-plan.md). Existing lanes must restart or rebuild before that tracked provisioning takes effect, and must verify the runtime toolchain before running Gradle.

> **In short.** A native Android companion app in `android/` captures dictated notes from a locked pocket in seconds, queues them durably offline, posts them as ordinary Flapboard tickets to a configurable intake line (`inbox` by default), supports live in-app follow-up chat on each captured ticket, and leaves routing, fan-out, and execution to an external always-on router agent governed by configurable provenance and trust policy.

**Why it matters.** Ideas captured while walking are lost if intake requires unlocking a laptop, navigating a web form, or trusting an unstable tunnel. Flapboard already serves any process that requires tickets in a lifecycle—personal, homelab, and software alike—with agents as first-class participants. Adding a zero-friction mobile capture client without special-casing Flapboard itself keeps the hub small, honest, and useful across every managed line.

**The shape.** Kotlin + Jetpack Compose in `android/` (path-filtered CI), Android on-device speech-to-text for Phase 1 (extensible to optional server-side audio transcription in Phase 3), a durable `Room` + `WorkManager` offline outbox deduplicated with `Idempotency-Key`, foreground SSE for in-app follow-up comments, bearer-token pairing over any reachable transport, and a documented **UnifiedPush** wake-only seam reserved for Phase 2.

**Cost.** Adds an `android/` workspace and path-filtered CI workflow inside this repository, plus verification (and any minimal config surface needed) for per-token provenance/trust overrides on the hub. Requires zero new special-case ticket types, zero Firebase dependency, and zero third-party chat bridges.

**Start at [§2](#2-phased-android-companion-app-and-speech-to-text)** for the client shape, or [§3](#3-offline-outbox-in-app-follow-up-and-failure-paths) for the queue and failure rules.

**Needs your ruling:** None.

**Reads with:** [`mobile-voice-intake-and-routing-plan.md`](mobile-voice-intake-and-routing-plan.md) (the accepted Phase 1 implementation plan, including the required restart/rebuild and runtime toolchain preflight for `MVI-D8`), [`human-gated-dag-and-bridge.md`](human-gated-dag-and-bridge.md) (self-filed human requests and the **Needs You** queue), [`../reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md) (trust tiers, provenance, and authorization), [`../glossary.md`](../glossary.md) (canonical terms).

---

## 1. Charter Boundaries and Universal Lifecycle

Flapboard serves **any process that requires tickets in a lifecycle** (`MVI-D1`), not only software repositories. Personal or homelab workspaces are ordinary managed [lines](../glossary.md) (`project.yaml`) alongside codebases, and agents participate as first-class actors across all of them.

- **Zero special-casing inside Flapboard:** Raw mobile captures land as ordinary tickets via `POST /v1/tickets` in a configurable target line (default: the built-in `inbox` holding queue, or any adopted intake line). Flapboard does not invent a separate voice-note table, intake daemon, or auto-splitter.
- **No execution in Flapboard:** Consistent with the charter, Flapboard stores raw captures, provenance, trust metadata, comments, and routed tickets. An external always-on router agent watches the intake line, clarifies ambiguities, splits multi-topic notes, and fans out concrete work to downstream lines and executors.
- **One canonical hub:** The Android app is a thin, single-operator client connecting to the operator's single canonical [hub](../glossary.md). It never acts as a peer-to-peer sync mesh or multi-human chat app.

## 2. Phased Android Companion App and Speech-to-Text

The companion app lives in **`android/` inside this repository** (`MVI-D2`), mirroring `frontend/`. Keeping the client beside the server keeps HTTP contracts, error handling, and docs in lockstep and makes it easy for any self-hoster to discover and build. CI path-filters Gradle builds to `android/**` so Go and Web UI changes pay zero Android build cost.

| Phase | Scope | Key components |
| :--- | :--- | :--- |
| **Phase 1 (Capture & Live Follow-Up)** | Fastest possible pocket-to-dictation capture, reliable offline queueing, and in-app follow-up conversation on captured tickets when online. | Kotlin + Jetpack Compose, home-screen widget / Quick Settings tile / app shortcut, `Room` + `WorkManager` offline outbox, `Idempotency-Key` writes, foreground SSE (`GET /v1/events`) for thread updates, bearer-token pairing. |
| **Phase 2 (Human Requests & Push Seam)** | Mobile **Needs You** queue (`decision \| approval \| action`), Outbox approvals, and wake-only background notifications. | **UnifiedPush** receiver (works with self-hosted `ntfy`, public `ntfy.sh`, or any distributor), hub-side wake-ping hook, mobile response buttons matching [`human-gated-dag-and-bridge.md`](human-gated-dag-and-bridge.md). |
| **Phase 3 (Full Client & Server Audio Option)** | Full line/ticket browsing, search, and optional raw-audio voice-note upload for server-side transcription. | On-device dictation remains available alongside optional audio recording + hub/external transcription pipeline. |

### Speech-to-text pipeline (`MVI-D3`)

- **Phase 1 default:** Android's built-in on-device speech-to-text (`SpeechRecognizer` / IME dictation) producing plain Markdown posted directly to `POST /v1/tickets`. No bundled ~150 MB STT model and no new host transcription service are required to ship Phase 1.
- **Phase 3 extensibility:** The local draft record stores a payload kind (`text` in Phase 1; reserved `audio` for Phase 3) and optional metadata so raw audio notes can later be uploaded for server-side transcription without breaking existing queued drafts or replacing on-device dictation.

### In-app follow-up chat (`MVI-D4`)

- Follow-up conversation with the routing agent happens **inside the Android app** as ordinary comments on the captured ticket (`POST /v1/tickets/{id}/comments`) streamed live via foreground SSE (`GET /v1/events`) while the app is open.
- External messaging bridges (Signal, WhatsApp, etc.) are explicitly out of scope for v1: one capture-to-reply loop avoids third-party bridge fragility, token juggling, and split conversation history.

## 3. Offline Outbox, In-App Follow-Up, and Failure Paths

### Pure vs. effectful split and one-writer rules

- **Pure client logic:** Outbox state transitions (`queued → sending → synced | paused_auth | failed_permanent`), retry backoff classification (network/5xx retryable vs. 400/413 permanent vs. 401/403 auth pause), empty-draft validation, and client UUID `Idempotency-Key` assignment are pure functions with no Android framework dependencies.
- **Effectful client shell (single writer: local outbox repository):** Persists drafts and pending comments in `Room`, schedules retries with `WorkManager` exponential backoff (initial delay 10 s, capped at 15 min) constrained to network connectivity, and owns the foreground SSE cursor (`last_event_id`).
- **Hub single writer:** `internal/hub` holds the store mutex and writes canonical Markdown (`ticket.md` / comment files) before updating SQLite and publishing SSE events. Duplicate client retries carrying the same `Idempotency-Key` return the original ticket or comment instead of creating duplicates.
- **External router single writer:** The router owns triage decisions on the intake line (see [§4](#4-external-router-contract-trust-and-pairing)). It never mutates the client's local queue.

### Degenerate inputs and failure paths

- **Empty or whitespace-only dictation:** Rejected locally before enqueueing; never sends an empty ticket or comment.
- **Oversized body (> 256 KiB, `model.MaxBodyBytes`):** Rejected locally before upload with a clear user-visible truncation/split prompt rather than looping indefinitely against `400`/`413`.
- **Offline capture and repeated retries:** Saved atomically to `Room` before the capture sheet dismisses. Every queued item carries a stable client-generated UUID `Idempotency-Key` reused across all retries until a `200`/`201` response is recorded.
- **Revoked or invalid bearer token (`401` / `403`):** Transitions the outbox to `paused_auth` without deleting any queued drafts, stops retry storms, and surfaces a re-pair prompt. After re-pairing, queued items resume in FIFO order with their original `Idempotency-Key`.
- **Bad target line (`400` / `404`):** Marks the affected item `failed_permanent` with the hub error message so the operator can retarget it to `inbox` or another adopted line without blocking subsequent items.
- **SSE disconnect / background kill:** Persists the cursor as `(hub identity, epoch, seq)`. On foreground resume, reconnects with the complete `GET /v1/events?since=<epoch>:<seq>` cursor so a sequence from an old epoch can never be mistaken for progress in the current one. When no cursor is stored, it first performs an initial sync of open captured tickets via `GET /v1/tickets/{id}` and then establishes live SSE. On an expired cursor or `resync_required`, it refreshes those tickets, adopts the authoritative resync cursor, and reconnects.
- **Concurrent duplicate tap:** Tapping Send twice generates one queued item (capture action disables while persisting to `Room`).

## 4. External Router Contract, Trust, and Pairing

### External router contract (`MVI-D5`)

An external always-on router agent (running outside Flapboard, e.g., on an always-on homelab host) watches the configured intake line using Flapboard's existing surfaces:

1. **Watch:** Subscribes to `GET /v1/events` (or `flapboard watch --for <intake-line> --actionable`) and drains `flapboard attention --for <intake-line>`.
2. **Clarify:** When a dictated note is ambiguous or missing detail, the router posts a comment on the raw ticket (optionally setting status to `needs_info`) so the operator can reply in-app from the phone.
3. **Fan out:** When clear, the router moves the ticket (`flapboard move`) or spawns concrete tickets in destination lines (`POST /v1/tickets`), records cross-references or links, and transitions the raw intake ticket to `resolved`.
4. **Crash / restart safety:** Because the intake queue is ordinary persisted tickets and `attention` tracks unanswered work independently of SSE drops, restarting the router neither loses nor double-processes already-resolved captures.

### Configurable trust and provenance policy (`MVI-D6`)

Flapboard already models `Ticket.Provenance`, `Ticket.Trust` (`trusted | peer | untrusted`), and `EffectiveTrust()` (`internal/model/model.go`). Mobile intake reuses this model directly rather than inventing a parallel schema:

- **Default for the owner's paired phone:** A bearer token bound to the operator's `human:<name>` actor defaults to `trusted` (matching local operator authority), with provenance identifying the mobile channel (e.g., `human:<name>` plus optional metadata `source: mobile-voice`).
- **Configurable policy override:** Trust and provenance are configurable per token or policy so operators can downgrade a specific device, shared tablet, or future server-transcribed audio pipeline to `peer` or `untrusted` without code changes.
- **Downstream consumer contract:** Always-on routers and executors read `effective_trust` and `provenance` to apply their own policy—for example, allowing read-only research or drafting automatically on `trusted` captures while parking destructive or external side-effects behind a human-gated request.

### Transport-agnostic bearer-token pairing (`MVI-D7`)

- The Android app accepts any reachable HTTP(S) hub base URL (Tailscale, dynamic DNS HTTPS, LAN, or reverse proxy) and a scoped bearer token pasted directly or scanned via QR code.
- Credentials are stored in the Android Keystore (encrypted preferences / keystore-backed storage) and never logged.
- No Tailscale SDK or proprietary tunnel is embedded in the app; network reachability stays an operator deployment choice.

## 5. Future UnifiedPush Wake-Only Seam (Phase 2)

Push notifications are **not** built in Phase 1, but Phase 1 must not lock the project into Firebase Cloud Messaging (FCM):

- **Why UnifiedPush:** UnifiedPush is an open Android standard supported by self-hosted `ntfy`, public `ntfy.sh`, NextPush, and other distributors. A single open-source APK works for any self-hoster without requiring a Google Firebase project, `google-services.json`, or Play Services.
- **Wake-only privacy rule:** When Phase 2 adds push, the hub emits only an empty or minimal wake ping (no ticket title, body, or comment text). Even users on a public distributor leak zero private content; the app wakes and fetches actual updates directly from the operator's hub over HTTPS/Tailscale.
- **Graceful fallback:** Devices without a UnifiedPush distributor continue working via foreground SSE and `WorkManager` periodic refresh.
- **Phase 1 non-interference:** Do not add Firebase dependencies or hardcode `ntfy` endpoints in Phase 1. Keep the app's background sync worker callable from both `WorkManager` and a future UnifiedPush receiver.

## 6. Compatibility and Skew Safety

- **Existing hub API:** Phase 1 posts to existing `POST /v1/tickets`, `POST /v1/tickets/{id}/comments`, `GET /v1/tickets/{id}`, and `GET /v1/events` routes with standard `Idempotency-Key` headers. No breaking wire or on-disk YAML changes are introduced.
- **Older clients / older hubs:** Unknown optional metadata (`source: mobile-voice`) or future Phase 2 push-endpoint fields are ignored safely by older clients and hubs.
- **Rollback safety:** Mobile-filed tickets are standard Markdown files under `<store>/<line>/<ID>-<slug>/ticket.md`. Uninstalling the app or reverting the router leaves every captured ticket intact.

## 7. Non-Goals

- **No bundled STT model or mandatory host audio server in Phase 1:** Android's built-in dictation covers v1; server-side audio transcription is deferred to Phase 3 as an option.
- **No Signal / WhatsApp / SMS bridge:** Follow-up chat lives inside the Android app on the captured ticket.
- **No push-notification server deployment in Phase 1:** UnifiedPush wake-only pings are reserved as a Phase 2 seam.
- **No multi-human collaboration:** Flapboard remains a single-operator hub; multi-user team apps are out of scope.
- **No execution engine inside Flapboard:** Splitting, planning, and executing routed tickets happen in external router/executor processes.

## 8. What Done Looks Like

Phase 1 is complete when an operator can verify all five behaviors end-to-end:

1. **Fast capture:** Opening the home-screen widget, Quick Settings tile, or shortcut on Android lands straight into dictation; confirming writes the note to `Room` immediately and dismisses without waiting on the network.
2. **Offline durability and idempotency:** Enabling airplane mode, capturing multiple notes, re-enabling network, and forcing a retry produces each ticket exactly once on the hub (verified by `Idempotency-Key` replay).
3. **Auth pause safety:** Revoking the mobile bearer token pauses the outbox with `paused_auth` without dropping queued drafts; re-pairing drains the queue in FIFO order.
4. **Live in-app follow-up:** When an external router agent replies to a captured ticket, the comment appears live in the Android thread over foreground SSE, and an in-app reply posts back as a normal Flapboard comment.
5. **Trust and CI isolation:** A hub test confirms a mobile token bound to `human:<name>` defaults to `effective_trust: trusted` and honors a configured override (`peer` / `untrusted`). Changes outside `android/` do not trigger Gradle builds in CI.

## 9. Resolved Questions

1. ✅ **OQ-MVI1: Where should Phase 1 Android tasks run `./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug` without JDK 17 or Android SDK 35 in the jail?**

   Before `MVI-D8`, a build lane editing `android/` ([`android/app/build.gradle.kts`](../../android/app/build.gradle.kts) requires Java 17 and `compileSdk = 35`) inherited a jail whose tracked [`yolo-jail.toml`](../../yolo-jail.toml) and [`mise.toml`](../../mise.toml) did not provision Java or the Android SDK. Running the Gradle gate therefore failed without `java` or `ANDROID_HOME`; waiving it would ship uncompiled Kotlin and break [`.github/workflows/android.yml`](../../.github/workflows/android.yml).

   - **A — Provision JDK 17 + Android SDK 35 in the jail.** Mount or install them (with SDK licenses accepted) and rebuild; lanes run Gradle locally.
   - **B — Run Android tasks on an Android-capable runner.** Keep the default jail Go/Node-only and verify Android tasks on a provisioned host or CI runner.
   - **C — Defer remaining Phase 1 Android tasks.** Hold hardening work until an Android-capable lane exists; keep the scaffold and Go tests.

   <!-- vantage: question id=OQ-MVI1 leaning="A (Provision JDK 17 + Android SDK 35 in the jail) — keeps tests-first local verification self-contained across mvi-outbox, mvi-capture, mvi-follow-up, and mvi-verify." -->

   _Leaning:_ A (Provision JDK 17 + Android SDK 35 in the jail) — keeps tests-first local verification self-contained across `mvi-outbox`, `mvi-capture`, `mvi-follow-up`, and `mvi-verify`.

   **Answer:**
   > **A (2026-12-26, owner ruling → `MVI-D8`).** Provision JDK 17 (`jdk17` via Nix) and `android-sdk` (via `mise`) directly in the repository's tracked [`yolo-jail.toml`](../../yolo-jail.toml) (and [`mise.toml`](../../mise.toml)) so every rebuilt or restarted contributor and build jail gets the Android toolchain out of the box. The ruling settles the provisioning mechanism, not the state of an already-running jail: apply it by restarting/rebuilding, verify Java 17, `sdkmanager`, `ANDROID_HOME`, and platform 35, then run `./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug` locally.

## Decision Ledger

| ID | Date | Ruling | Notes |
| :--- | :--- | :--- | :--- |
| `MVI-D1` | 2026-12-24 | Flapboard serves any lifecycle process with agent participation; raw voice captures land as ordinary tickets in a configurable intake line (default `inbox`). | Zero special-casing inside Flapboard; personal/homelab workspaces are ordinary managed lines. |
| `MVI-D2` | 2026-12-24 | Build a native Android companion app (Kotlin + Jetpack Compose) in `android/` inside this monorepo with path-filtered CI, shipped in three phases. | Phase 1: capture + offline outbox + live follow-up; Phase 2: **Needs You** + UnifiedPush seam; Phase 3: full client + optional server-side audio. |
| `MVI-D3` | 2026-12-24 | Use Android's built-in on-device speech-to-text for Phase 1; keep draft model extensible for optional server-side audio transcription in Phase 3. | On-device dictation remains available even after server-side audio is added. |
| `MVI-D4` | 2026-12-24 | Build follow-up chat inside the Android app as ordinary ticket comments over foreground SSE. | No Signal/WhatsApp bridge for v1. |
| `MVI-D5` | 2026-12-24 | Route and fan out raw captures via an external always-on router agent watching the intake line (`watch`/`attention` + comment/`move`/spawn/`resolve`). | Keeps execution strictly outside Flapboard. |
| `MVI-D6` | 2026-12-24 | Reuse `Provenance` / `Trust` / `EffectiveTrust()` (`trusted` by default for owner's `human:<name>` token), configurable per token or policy. | Allows downgrading specific devices or future audio pipelines to `peer` or `untrusted`. |
| `MVI-D7` | 2026-12-24 | Pair via any reachable hub base URL + scoped bearer token (paste or QR) stored in Android Keystore; reserve **UnifiedPush** wake-only pings for Phase 2. | Transport-agnostic (Tailscale, DDNS HTTPS, LAN); zero Firebase lock-in. |
| `MVI-D8` | 2026-12-26 | Provision JDK 17 (`jdk17` in `install.nix`) and `android-sdk` (`install.mise`) in the repository's tracked `yolo-jail.toml` and `mise.toml` so every contributor and build lane runs Gradle locally ([`OQ-MVI1`](#OQ-MVI1) Option A). | Keeps `mvi-outbox`, `mvi-capture`, `mvi-follow-up`, and `mvi-verify` self-contained without machine-local overrides. |

---
title: "Mobile voice intake and trust-fed routing — Phase 1 companion plan"
status: accepted
stage: DECIDED
planning-actions: none
updated: 2026-12-26
next: "Restart or rebuild the workspace jail to apply MVI-D8, pass the Android toolchain preflight, then harden mvi-outbox and mvi-capture in parallel before finishing mvi-follow-up, mvi-operator-docs, and mvi-verify in dependency order."
depends-on:
  - mobile-voice-intake-and-routing.md
summary: "Accepted Phase 1 build plan reconciled to the Android scaffold, additive hub policy, and MVI-D8 toolchain ruling, with an explicit jail-apply and preflight prerequisite for Gradle-gated work."
---

# Mobile voice intake and trust-fed routing — Phase 1 Companion Plan

**Status:** 2026-12-26. Accepted Phase 1 companion plan for [`mobile-voice-intake-and-routing.md`](mobile-voice-intake-and-routing.md), reconciled against the current tree. The design document remains authoritative; this plan identifies the missing Phase 1 work without reopening `MVI-D1`–`MVI-D8`. `MVI-D8` settles that tracked jail configuration provisions JDK 17 and Android SDK 35, but a running lane does not acquire that configuration retroactively. Before any Gradle-gated task, restart or rebuild the workspace jail, then pass the Android toolchain preflight below.

## Reconciled trunk baseline

The following design-owned pieces are already present at the 2026-12-25 base and are inputs to the tasks below, not work to recreate:

- `android/` is a Kotlin + Jetpack Compose workspace with `:core` and `:app`; `.github/workflows/android.yml` path-filters Android tests and debug APK assembly.
- The Android core has pure draft validation, retry classification, 10 s-to-15 min backoff calculation, `Idempotency-Key` generation, pairing-URI parsing, and an OkHttp client for ticket/comment writes and ticket refresh.
- The app has Room-backed outbox rows, `WorkManager` upload entry points, encrypted Keystore-backed credential storage, a Quick Settings tile, a static shortcut, speech recognition, recent captures, and a comment-thread screen.
- Host config supports additive per-token `provenance` and `trust` fields. `internal/server/mobile_intake_test.go` already proves trusted human-actor defaults, peer/untrusted overrides, ticket/comment idempotency replay, clarification, reply, move, alias preservation, and resolution through ordinary Flapboard routes.

The scaffold does not yet establish the complete Phase 1 behavior in the design. In particular, it lacks a home-screen widget; durable SSE cursor/epoch recovery; an atomic `SENDING` claim and recoverable interrupted work; an operator-visible retarget path for permanently failed captures; path-complete Android verification; and operator-facing setup, trust, and recovery documentation. Those are the remaining deliverables.

## Implementation boundaries

- Use existing ticket, comment, SSE, idempotency, policy, and move surfaces. Do not add a voice-note endpoint, ticket kind, canonical mobile sidecar, or special routing lifecycle inside Flapboard.
- Keep the Kotlin `:core` module free of Android framework types. State classification and pairing parsing remain pure and unit-testable there; Room, WorkManager, Keystore, speech APIs, and UI live in `:app`.
- `OutboxRepository` is the only local writer for capture state. SSE cursor state may be persisted alongside the local app state but must not be written by a composable or worker directly.
- Preserve skew safety: the Android client relies only on existing routes and additive optional config fields. A newer app must continue to provide ordinary JSON against an older hub, and an older hub ignores `tokens[].provenance` / `tokens[].trust` rather than gaining authority from them.
- Do not silently retry a permanently refused payload. Keep its body, `Idempotency-Key`, error, and original `createdAtMs` intact until the operator edits, retargets, retries, or cancels it explicitly.
- Phase 2 UnifiedPush and Needs You handling, and Phase 3 full browsing/server audio, remain deferred. Phase 1 may add only reusable worker and payload-kind seams.

## Task map

| Task | Primary paths |
| :--- | :--- |
| `mvi-outbox` | `android/core/`, `android/app/src/main/kotlin/dev/flapboard/android/data/`, focused Kotlin tests |
| `mvi-capture` | `android/app/src/main/`, `android/app/src/main/res/`, focused Kotlin/Android UI tests |
| `mvi-follow-up` | `android/core/`, `android/app/src/main/kotlin/dev/flapboard/android/data/`, `ThreadScreen.kt`, focused tests |
| `mvi-operator-docs` | `README.md` or a focused `docs/reference/mobile-voice-intake.md`, Android build/setup notes |
| `mvi-verify` | `android/`, `.github/workflows/android.yml`, focused Go mobile-intake tests |

## Android toolchain prerequisite

`MVI-D8` settles the repository-owned provisioning choice; it is not evidence that an already-running jail has applied it. Before the first Gradle gate in a lane, restart or rebuild the workspace jail from the updated `yolo-jail.toml` / `mise.toml`. Then run this preflight in the refreshed environment:

```sh
set -eu
java -version 2>&1 | grep -E '^(openjdk|java) version "17\.'
command -v sdkmanager
sdkmanager --version
test -n "$ANDROID_HOME"
test -d "$ANDROID_HOME/platforms/android-35"
```

Do not run the task gate until `java` reports major version 17, `sdkmanager` resolves on `PATH`, `ANDROID_HOME` is non-empty, and the Android 35 platform directory exists. Re-run the same preflight before later Gradle gates if the lane, shell, or environment has been recreated. Passing the tracked configuration check is not a substitute for this runtime evidence.

## Tasks

### Task mvi-outbox: Make the offline queue crash-safe, FIFO, bounded, and operable

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add a Room transaction/DAO claim that atomically selects the oldest eligible `QUEUED` row, persists `SENDING`, and prevents two workers from uploading the same row concurrently. Process-start recovery returns stale `SENDING` rows to `QUEUED` without changing their `Idempotency-Key`, payload, target, or order.
  - **c2:** Persist and display `Synced`, `PausedAuth`, and `FailedPermanent` outcomes exactly once. A `401`/`403` pauses the affected row and all remaining eligible work without deleting data; re-pairing resumes paused rows in original FIFO order and preserves each original key.
  - **c3:** Make `WorkManager` retry scheduling enforce the pure 10-second exponential backoff and 15-minute cap rather than merely calculating it. Network/408/429/5xx outcomes retry; 400/404/413/422 stop as permanent; 2xx responses record the canonical remote ID/display ID and never upload again.
  - **c4:** Ensure the database and worker preserve a stable key across duplicate taps, process death, reinstall-safe restart within the app's retained storage, and duplicate `Idempotency-Key` replay. Replaying an existing ticket or comment records the same remote identity and moves the row to `SYNCED`.
  - **c5:** Support a single-writer operator repair for a `FAILED_PERMANENT` row: edit body/target for a new canonical write while explicitly generating a new key only if the payload or target changed; an unmodified retry must reuse the original key. Expose cancel/delete only as an explicit action, never as a side effect of auth, network, or validation failure.
  - **c6:** Pure-core tests cover UTF-8 body size, whitespace rejection, status transitions, FIFO ordering, backoff capping, permanent/auth/network classification, and key preservation/replacement. DAO/worker tests cover interrupted `SENDING` recovery and one-writer exclusion.
- **Tests first:** Add focused pure-core and Room/worker regressions for interrupted sending, paused-queue ordering, and permanent retarget key semantics before changing the worker/repository.
- **Gate:** Pass the Android toolchain prerequisite above, then `cd android && ./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug`.
- **Fence:** no Flapboard route, canonical ticket file, or SQLite schema changes; local Room schema/version changes are allowed only with a tested migration or explicit no-data reset policy before the first public release.

### Task mvi-capture: Complete fast capture, pairing, and failure recovery UI

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Provide all Phase 1 launch affordances named by the design: home-screen AppWidget, Quick Settings tile, and app shortcut. Each opens capture at the dictation surface; microphone permission denial leaves editable keyboard input and a clear retry path instead of a stuck listening state.
  - **c2:** Dictation confirmation disables duplicate submission while Room persistence is in flight, dismisses or returns to the capture list only after the insert succeeds, and never waits for the network. An insert failure is visible and leaves the draft text available for retry.
  - **c3:** Continue using Android speech recognition/IME for plain text only; reserve `AUDIO` in the model but do not add an audio recorder, upload route, bundled model, host transcription dependency, or Firebase dependency.
  - **c4:** Pairing accepts a reachable HTTP(S) base URL and bearer token directly and accepts the documented `flapboard://pair?...` URI via paste or Android's `ACTION_VIEW` intent filter (invoked by the system camera/QR scanner; no in-app camera QR scanner dependency is required) without creating a second credential format. Persist credentials only through `CredentialStore`; never log token values or decoded QR contents.
  - **c5:** The pairing test checks the existing authenticated project route, then saves/resumes atomically. Invalid/revoked credentials remain visible as auth-paused queue state and lead to re-pairing rather than dropping drafts or retrying in a loop.
  - **c6:** Permanent failures render the hub error and an editable retarget/review flow. The operator can move a bad target to `inbox` (or another line) without clearing the row or blocking later eligible rows.
- **Tests first:** Add pure/UI-state tests for double-submit prevention, permission-denied fallback, post-persist dismissal, and failed-item retargeting before wiring the remaining UI.
- **Gate:** Pass the Android toolchain prerequisite above, then `cd android && ./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug`.
- **Fence:** no wake-only push, Needs You UI, full line browser, or audio upload; preserve the existing single-operator pairing model.

### Task mvi-follow-up: Make foreground threads replay-safe across reconnect, move, and process restart

- **After:** mvi-outbox
- **Seat:** build
- **Waits on questions:** none
- **Dependency rationale:** Reply writes and thread recovery must use the completed durable outbox and local single-writer seams rather than posting directly from Compose.
- **Criteria:**
  - **c1:** Persist SSE progress as `(hub identity, epoch, seq)` through the local repository after every accepted event. Keep the cursor out of per-composable mutable state. A base-URL/token change selects a different hub identity, and an authoritative epoch change invalidates progress from the old epoch; neither case may reuse a sequence number from another epoch.
  - **c2:** Ordinary foreground reconnects send the stored cursor verbatim as `GET /v1/events?since=<epoch>:<seq>` (or `Last-Event-ID: <epoch>:<seq>`), never as a sequence-only cursor. When no cursor is stored, perform an initial thread sync through `GET /v1/tickets/{id}`, then establish foreground SSE without historical replay. On an expired cursor, `resync_required`, read error, or `404` fallback, rebuild open captured threads through `GET /v1/tickets/{id}`, adopt the authoritative resync `(epoch, seq)` when one is supplied, and reconnect without duplicating local comments.
  - **c3:** Refresh only events concerning captured/open threads, tolerate unknown additive event fields/types, and coalesce bursts without dropping a final refresh. Ticket moves and aliases remain usable because capture records retain both the original canonical ID and the latest `remoteTicketId`/display ID returned by refresh.
  - **c4:** Replies route through `OutboxRepository` with their own stable idempotency keys and parent-comment IDs; they remain visible locally while queued, auth-paused, or permanently failed, and appear once after replay or server refresh.
  - **c5:** SSE runs only while the app is foreground. Background, process death, and network loss stop streaming without cancellation leaks; on foreground resume, reconnect with the durable `<epoch>:<seq>` cursor when present, otherwise perform the explicit initial thread sync before establishing the stream. Refresh each open thread as the recovery fallback after cursor expiry or epoch reset.
  - **c6:** Tests cover unchanged cursor reconnect, cursorless initial sync, stale/changed epoch, move-alias refresh, burst coalescing, `resync_required`, unknown event types, offline reply queueing, and idempotent server replay. No Firebase or UnifiedPush receiver is introduced.
- **Tests first:** Add deterministic SSE parser/cursor and thread-state regressions, including cursorless startup, a changed epoch, and moved ticket, before replacing the in-memory cursor.
- **Gate:** Pass the Android toolchain prerequisite above, then `cd android && ./gradlew :core:test :app:testDebugUnitTest` plus the existing focused Go SSE/idempotency packages named by `mvi-verify` when touched.
- **Fence:** no HTTP/SSE wire rename and no broad project stream in place of the foreground ticket-aware recovery seam.

### Task mvi-operator-docs: Document mobile setup, trust, and skew-safe operation

- **After:** mvi-capture, mvi-outbox, mvi-follow-up
- **Seat:** docs
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add a discoverable Android section to `README.md` or a focused `docs/reference/mobile-voice-intake.md` linked from it. Explain build prerequisites, debug APK location, path-filtered CI, first pairing, direct/URI pairing, supported transports, and all three capture entry points.
  - **c2:** Show the host-only token configuration for the owner's `human:<name>` actor, including optional `provenance` and explicit `trust: peer|untrusted` overrides. State that provenance is non-cryptographic metadata and that the authoritative actor/token binding still governs authorization; do not instruct operators to trust client-supplied headers.
  - **c3:** Document offline queue states, exact idempotency behavior, 401/403 re-pair flow, 400/404/413 permanent failure and retarget flow, SSE foreground/resume behavior, and the fact that token rotation requires re-pairing.
  - **c4:** Document the external router boundary: ordinary watch/attention intake, comment clarification, mobile reply, move/spawn, and resolve. Keep Flapboard free of an embedded router and define no private mobile ticket schema.
  - **c5:** State skew/rollback behavior: older hubs use existing ticket/comment/event routes and ignore optional token metadata; older Android builds ignore future fields and Phase 2 push seams. Uninstalling or clearing Android app storage destroys unsynced local drafts, so operators must sync first; already-created canonical hub tickets/comments survive app uninstall.
- **Gate:** run the plan checker, repository Markdown link/reference check available for the touched docs, and `git diff --check`.
- **Fence:** documentation describes only shipped Phase 1 behavior plus explicitly labeled deferred Phase 2/3 seams; it must not claim UnifiedPush or server-audio support.

### Task mvi-verify: Prove Phase 1 and CI isolation end to end

- **After:** mvi-follow-up, mvi-capture, mvi-operator-docs
- **Seat:** verify
- **Waits on questions:** none
- **Criteria:**
  - **c1:** A focused Android test proves an offline ticket and reply are durably queued, retain keys through simulated worker interruption, drain FIFO after network recovery, and replay the same remote IDs without duplicates.
  - **c2:** A focused Go/HTTP integration test proves mobile per-token provenance/trust defaults and overrides for tickets/comments, 200 idempotent replays, an ordinary router clarification/reply, move/alias preservation, and final resolution. Existing `internal/server/mobile_intake_test.go` must remain passing or be extended in place.
  - **c3:** A thread integration test or deterministic fake-server test proves foreground SSE delivery, cursorless initial sync, disconnect/reconnect with the persisted `<epoch>:<seq>` cursor, stale-epoch refresh, and reply upload through the durable queue.
  - **c4:** An Android instrumentation/UI or equivalent repository-owned deterministic smoke test covers quick launch to dictation, double-send suppression, permission-denied text fallback, post-queue return, auth pause/re-pair, and permanent retarget. If CI cannot provision an emulator, the workflow must still run the pure/in-process UI-state proof and assemble the debug APK; the missing device proof is stated as an explicit verification limitation, not represented as end-to-end coverage.
  - **c5:** `.github/workflows/android.yml` runs on `android/**` and its own workflow only, while representative Go/frontend-only path changes do not select Gradle. Its Android job runs `:core:test`, `:app:testDebugUnitTest`, and `:app:assembleDebug` with pinned Java/Gradle behavior.
  - **c6:** Run the focused Android tests/assembly, focused Go mobile-intake/SSE tests, plan validation, available Markdown checks, and `git diff --check`. Do not substitute a whole-module Go-heavy run on the unproved base for the named focused proof.
- **Tests first:** The end-to-end criteria are executable tests or a documented deterministic smoke harness; screenshots or a manual checklist alone do not satisfy them.
- **Gate:** Pass the Android toolchain prerequisite above, then `cd android && ./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug`; `go test ./internal/config ./internal/server -run 'TokenProvenance|MobileIntake'`; `tillr-item sync --check-plan docs/design/mobile-voice-intake-and-routing-plan.md --root . --json`; then repository Markdown checks and `git diff --check`.
- **Fence:** unrelated red checks are reported as trunk/tooling obstacles; do not broaden this plan into Phase 2 or change policy semantics to make mobile tests pass.

## Deferred phases (explicitly outside this plan)

- **Phase 2:** Mobile Needs You handling, Outbox approval actions, UnifiedPush registration, and a hub wake-only ping hook. No ticket body/title/comment text may travel through a distributor.
- **Phase 3:** Full line/ticket browsing and search, plus optional raw-audio recording/upload and external transcription. Text dictation remains a first-class capture path.

## Delivery checks

- Captured notes are ordinary tickets in `inbox` by default or a configured adopted line; no mobile-specific canonical data model is introduced.
- Every durable write uses a stable client UUID until either a replayable 2xx is recorded or the operator deliberately changes the payload/target and receives a new key.
- 401/403 pauses without loss; invalid target/oversize payloads are permanent and operable, not infinite retries.
- A router interacts only through ordinary ticket/comment/watch/attention/move/status surfaces, and comments remain the sole in-app conversation channel.
- Token-derived provenance/trust is additive, configurable, ignored by older hubs, and never replaced by app-supplied claim fields.
- No Go/frontend-only change triggers the Android workflow, and all public Phase 1 capture/trust/reconnect behaviors have focused automated proof.
- `tillr-item sync --check-plan docs/design/mobile-voice-intake-and-routing-plan.md --root . --json` is clean and `git diff --check` has no findings.

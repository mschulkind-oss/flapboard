---
title: "Seed plan: mobile voice intake and trust-fed routing"
status: draft
stage: DESIGN
updated: 2026-12-24
summary: "Companion seed plan for mobile-voice-intake-and-routing.md. Incomplete until expanded by a planner against the current tree."
depends-on:
  - mobile-voice-intake-and-routing.md
---

# Seed plan: mobile voice intake and trust-fed routing

**Status:** 2026-12-24 — seeded during design; not a hand-off, and incomplete until expanded by a planner against the current tree.

**Precedence:** [`mobile-voice-intake-and-routing.md`](mobile-voice-intake-and-routing.md) wins on all behavior and architectural decisions. Do not build directly from this seed.

## Phase 1 Milestones (To Expand Against the Tree)

1. **M1 — `android/` scaffold, path-filtered CI, and Keystore pairing:**
   - Initialize Kotlin + Jetpack Compose project under `android/` with Gradle wrapper and JVM unit tests.
   - Add a path-filtered GitHub Actions workflow triggering only on `android/**` so Go/Web UI PRs do not run Gradle.
   - Implement base URL + bearer-token configuration (paste and optional QR scan) persisted in Android Keystore, plus a connection check against hub health/auth endpoints.

2. **M2 — Pocket-to-dictation capture and durable offline outbox:**
   - Build capture entry points (home-screen widget, Quick Settings tile, app shortcut) launching straight into dictation using Android `SpeechRecognizer` / IME input.
   - Keep pure queue state transitions, retry classification, empty/oversize validation (`MaxBodyBytes`), and UUID `Idempotency-Key` generation in a framework-free Kotlin module with unit tests.
   - Implement `Room` storage (`payload_kind = text`, extensible for Phase 3 `audio`) and `WorkManager` upload worker posting to `POST /v1/tickets` and `POST /v1/tickets/{id}/comments`.
   - Pause queue on `401`/`403` (`paused_auth`) without deleting drafts; resume FIFO after re-pairing.

3. **M3 — In-app follow-up thread and foreground SSE:**
   - Display recently captured tickets and their comment threads directly in the app.
   - Subscribe to `GET /v1/events?since=<cursor>` while in foreground, falling back to `GET /v1/tickets/{id}` refresh on cursor expiry or resume.
   - Allow posting follow-up replies through the same durable offline outbox.

4. **M4 — Hub configurable per-token provenance and trust override check:**
   - Check how bearer tokens in `internal/config` and `internal/server` currently bind actor, `provenance`, and `trust` fields on `POST /v1/tickets`.
   - Add only the minimal additive config/wiring needed so a token bound to `human:<name>` defaults to `effective_trust: trusted` and can be explicitly overridden (`peer` / `untrusted`) in config, with Go tests covering default, override, and `Idempotency-Key` replay.

5. **M5 — External router contract verification:**
   - Verify end-to-end with an integration test simulating the external router: mobile ticket arrives in configured intake line with expected `provenance`/`effective_trust`, router posts clarifying comment, client receives it, client replies, router moves/spawns and resolves the raw ticket.

## Deferred Phases (Not in Phase 1)

- **Phase 2 — Human requests and UnifiedPush wake-only seam:**
  - Add mobile **Needs You** view and `decision | approval | action` response buttons aligned with [`human-gated-dag-and-bridge.md`](human-gated-dag-and-bridge.md).
  - Add generic **UnifiedPush** receiver in `android/` (compatible with self-hosted `ntfy`, public `ntfy.sh`, and other distributors) plus a wake-only ping hook on the hub carrying zero ticket text.
- **Phase 3 — Full mobile client and optional server-side audio:**
  - Add line/ticket browsing, search, and Outbox approvals.
  - Add optional raw-audio voice-note recording (`payload_kind = audio`) uploaded for server-side transcription while preserving on-device dictation as a first-class option.

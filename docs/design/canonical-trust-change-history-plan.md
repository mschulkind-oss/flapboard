---
title: "Ticket and comment trust changes live in append-only Markdown sidecars — Companion Build Plan"
status: accepted
stage: DECIDED
planning-actions: none
next: "Build Tasks th-model, th-store, th-policy, th-index, th-hub, th-http, and th-cli in dependency order"
depends-on:
  - canonical-trust-change-history.md
tags: [plan, policy, provenance, trust, store, reindex, history]
summary: "Build plan for canonical ticket/comment trust-change sidecars, policy, indexing, events, HTTP, and CLI."
---

# Ticket and comment trust changes live in append-only Markdown sidecars — Companion Build Plan

**Status:** 2026-12-21. Planned against `600263ef44487b9e5162ac548acf7c2f5e0d9983`; the design was settled against `8920db9`.

**Design:** [`canonical-trust-change-history.md`](canonical-trust-change-history.md). The design wins on behavior; this plan is the first thing to be wrong. When a named helper moves or the surrounding API has drifted, preserve the design and existing house style rather than forcing the old shape. Stop and report rather than inventing a replacement if a design invariant cannot be met.

## Map

| Task | Primary paths |
| :--- | :--- |
| `th-model` | `internal/model/model.go`, `internal/model/model_test.go` |
| `th-store` | `internal/store/store.go`, `internal/store/store_test.go` |
| `th-policy` | `internal/config/config.go`, `internal/config/config_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go` |
| `th-index` | `internal/index/index.go`, `internal/index/index_test.go` (and a focused test file if clearer) |
| `th-hub` | `internal/hub/hub.go` or a focused `trust.go`, hub tests |
| `th-http` | `internal/server/server.go`, focused server files, server tests |
| `th-cli` | `internal/cli/cli.go`, `internal/cli/docs.go`, focused CLI files/tests |

## Reuse and house style

- Reuse the `defect-verification.md` sidecar parsing/writing pattern and `splitFrontmatter`; do not put history in `ticket.md` or comment frontmatter.
- Reuse `writeFileAtomic`, `findTicketDirLocked`, `readTicketDir`, `NormalizeCommentID`, and the existing ULID dependency. A new history file must be create-once; prior files are never rewritten.
- Keep model/store/index methods pure or single-responsibility where the design names them. The store is the only canonical history writer.
- Follow the existing index pattern: take `eventMu` and `Index.mu` in the established order, commit the SQLite state plus event in one transaction, then publish through the registered publisher. No direct publish on a failed transaction.
- Reuse `checkTicketInScope`, the policy `readGate`, `requireAuthOrHumanSession`, `hasAdminHumanSession`, `checkSameOriginCSRF`, `writeError`, and `dedicatedRouteSkewError`. Treat caller-supplied actor, actor-kind, provenance, source-reference, or rule identity values as inert: ignore `actor_kind` and `source_ref` as the compatibility contract requires, and never accept any such field as authoritative attribution.
- New CLI behavior belongs in the command registry and root help so `docs`/`__schema` anti-rot tests stay authoritative.
- The implementation must not touch `.tillr/`, change existing route response shapes, add UI projections, create a declarative auto-trust language, or alter `trusted_authors` Gate-1 behavior.

## Tasks

### Task th-model: Define and validate the trust-change record

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `model.TrustChange` with the YAML/JSON fields from design §2.2, plus `TrustTargetTicket`, `TrustTargetComment`, `TrustActorHuman`, `TrustActorAgent`, `TrustActorRule`, and a no-value-safe `OldTrust` tag (no `omitempty`).
  - **c2:** Add `NormalizeTrust`; it trims, lowercases, accepts only `trusted|peer|untrusted`, and rejects empty/unknown values.
  - **c3:** Add `ValidateTrustChange` covering every invariant in design §2.2: ULID and canonical ticket ID, target/comment consistency, normalized comment ID, recognized trust values, changed `old`/`new`, actor/rule consistency, trimmed non-empty bounded reason, and a non-zero UTC-equivalent timestamp.
  - **c4:** Add table-driven unit tests for valid ticket/comment/rule records and each fail-closed boundary, including an initially unset `old_trust`, a lower-case/trimmed trust normalization case, malformed IDs, `old_trust == new_trust`, bad actor/rule combinations, reason whitespace/size, and zero time.
- **Tests first:** Add the new model tests before implementation and run only that package with the new test-name filter; the first run must fail on missing symbols, not because of unrelated setup.
- **Gate:** `go test ./internal/model -run 'Trust(Change|Normalization)|NormalizeTrust|ValidateTrustChange'`.
- **Fence:** no store, policy, HTTP, or CLI changes.

### Task th-store: Persist immutable history and update only the target trust

- **After:** th-model
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `DeriveTrustSourceRef` with the comment-first/ticket fallback order in design §3.1.
  - **c2:** Add store errors for unchanged trust and implement `ChangeTicketTrust`, `ChangeCommentTrust`, and `ListTrustHistory` under `MarkdownStore.mu` with the exact history-first ordering, canonical-field population, validation, no-op behavior, and lazy `0755` directory creation specified in design §3.2.
  - **c3:** Each history record is written once as `<YYYYMMDDTHHMMSSZ>-<ULID>.md` with `0644`, frontmatter plus an empty body. Refuse overwrite, ignore non-`.md` files and directories, validate filename ULID versus record ID, fail closed on malformed `.md`, and return records sorted by `changed_at ASC, id ASC`.
  - **c4:** Ticket mutation changes only `trust` plus `updated_at`; comment mutation changes only the comment's `trust` and leaves `ticket.md` untouched. Provenance, source reference, sensitivity, lifecycle state, comment timestamp, and bodies remain byte-equivalent in model terms.
  - **c5:** `markdownWriteFault` failures on the target Markdown write remove the just-created history file; no directory is created for no-op changes. Cover ticket and comment failures.
  - **c6:** Extend `TicketBundle` with `TrustHistory` and make `LoadAll` fail closed if any history file is malformed. Existing update, edit, move, and slug-rename paths preserve sidecars without reading or rewriting them.
- **Tests first:** Add focused store tests that compile only after the model task and prove ticket/comment history, truthful empty old trust, ordering, malformed-file failure, no-op/no-directory, immutable metadata, rollback cleanup, `LoadAll`, and move/ordinary rewrite preservation.
- **Gate:** `go test -race ./internal/store -run 'Trust(Change|History)|Move.*TrustHistory|LoadAll.*Trust'`.
- **Fence:** do not add index or HTTP state; canonical Markdown is the only source under test.

### Task th-policy: Authorize trust changes and preserve token capability through config

- **After:** th-model
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `TokenEntry.TrustChanger` and `ResolvedToken.TrustChanger` (`trust_changer`, default false), and add `Principal.TrustChanger`. Propagate it through normal, binding, jail, poller, bridge, and proxy token constructors without changing older unknown-field behavior.
  - **c2:** Add `policy.ActionTrustChange = "trust:change"`; aliases `trust_change` and `change_trust` normalize to it, and policy explain/rules require no special command registry path.
  - **c3:** `Engine.Evaluate` denies poller, bridge, anonymous, and consumer principals; explicit `deny`/`require_human` rules still take precedence; a matching explicit `allow` is never an authorization override by itself—it proceeds to the same built-in capability and binding gate. That gate defaults host humans to allowed `RequireHuman`; allows a `TrustChanger` token with no bindings, or with an active maintainer binding for the target project; and otherwise returns `RequireHuman`/not allowed. Viewer/reporter/maintainer role and explicit `allow` alone never grant the action.
  - **c4:** Explicit `deny` or `require_human` outranks the token capability. Explicit `allow` cannot authorize an ordinary (`TrustChanger == false`) token, and cannot authorize an opted-in bound token that lacks an active maintainer binding for the target project, including a token whose maintainer binding belongs only to another project or whose target-project role is viewer/reporter.
  - **c5:** Config round-trip/validation tests cover default false, true propagation, legacy scoped/unscoped tokens, bindings, and proxy tokens. Policy table tests cover aliases, every refused principal kind, host human, legacy token, bindings, explicit deny/require-human overrides, and the two explicit-allow non-bypass cases: an ordinary token and an opted-in token without the target project's maintainer binding.
- **Tests first:** Start with `internal/policy/policy_test.go` and `internal/config/config_test.go` tests for the new action/capability; run only those named tests red.
- **Gate:** `go test -race ./internal/config ./internal/policy -run 'TrustChanger|TrustChange'`.
- **Fence:** no canonical writer and no request-handler bypass of `Engine.Evaluate`.

### Task th-index: Project canonical history into schema v26

- **After:** th-store
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Bump the target schema from `25` to `26`, include `trust_history` in schema reset/drop behavior, create its two-column lookup index, and avoid a foreign key on `ticket_id` exactly as design §5 specifies.
  - **c2:** Add insert/load helpers that preserve `recorded_ticket_id` from the sidecar and use the current bundle ticket ID for `ticket_id`.
  - **c3:** Add atomic `UpsertTicketTrustAndEvent` and `UpdateCommentTrustAndEvent` paths: each updates only the indexed trust state, inserts history, appends the corresponding event, and commits before publication. Add ordered `ListTrustHistory` with canonical-ID/alias resolution and an optional comment filter that returns an empty non-nil slice.
  - **c4:** `Index.Rebuild` clears/repopulates `trust_history` from `bundle.TrustHistory`. `moveTicketAndEvent` rekeys `trust_history.ticket_id` while leaving `recorded_ticket_id` unchanged.
  - **c5:** Index tests cover schema 26, live ticket/comment transactions, ordering, history IDs after aliases, move rekey parity, rebuild parity, and the delete-database/rebuild round trip. Assert no cascade loss during move.
- **Tests first:** Add focused index tests and run only those test names; do not rely on full-package runs until the implementation is complete.
- **Gate:** `go test -race ./internal/index -run 'TrustHistory|TrustChanged|Move.*Trust'`.
- **Fence:** no route or CLI behavior; no canonical `trust-history/*.md` writes in index code.

### Task th-hub: Coordinate canonical writes, index commits, and attributable events

- **After:** th-policy, th-index
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add hub ticket/comment trust-change methods plus `Hub.ApplyTicketTrustRule` and `Hub.ApplyCommentTrustRule`. Authoritative actor fields come from the method's principal/rule seam; caller-supplied identity or source fields never become attribution inputs.
  - **c2:** Person/token/rule entry points derive attribution exactly as design §4.3. Hub-internal rule methods are not exposed through request structs and require a non-empty rule ID. If a request body or internal API shape carries `actor_kind`, `actor`, `rule_id`, `source_ref`, or `provenance`, the hub overwrites or ignores it before validation and persistence; in particular, ignored HTTP `actor_kind`/`source_ref` spoof values must not be rejected as an invalid request.
  - **c3:** Canonical store write happens before SQLite publication. On store or index error, do not publish; preserve the design's SQLite-recovery-via-reindex behavior for a post-canonical index failure.
  - **c4:** Emit `ticket.trust_changed` / `comment.trust_changed` with all metadata from design §6 and minimal payload only. Never include `reason`, ticket body, or comment body. Quarantined and compartment filtering remains delegated to the existing event pipeline.
  - **c5:** `Hub.ListTrustHistory` delegates to the index and supports the comment filter after alias resolution. No trust changes occur in update, comment edit, admission, refresh, bridge apply, read, reply, resolve, or defect-verification flows.
  - **c6:** Hub tests cover human, agent, rule, immutable metadata, no-op, canonical-before-index fault behavior, event payload redaction, and ordinary workflows not writing history.
- **Tests first:** Add focused hub tests for the public and internal rule paths; initially run only their names.
- **Gate:** `go test -race ./internal/hub -run 'Trust(Change|History)|TrustChanged'`.
- **Fence:** keep policy decisions reusable by the server; do not add a separate authorization policy inside the hub.

### Task th-http: Add the three scoped HTTP routes

- **After:** th-hub
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Register `POST /v1/tickets/{id}/trust`, `POST /v1/tickets/{id}/comments/{cid}/trust`, and `GET /v1/tickets/{id}/trust-history` with the auth/session wrapper. Existing routes and response shapes remain unchanged.
  - **c2:** POST bodies consume `trust` and `reason` with a bounded reader; reject malformed JSON, missing/invalid trust, blank or oversized reason, malformed comment ID, and no-op changes with the settled error codes. Caller-supplied `actor_kind` and `source_ref` fields are ignored as required by design §8.2, as are `X-Actor` and other attribution fields; they cannot be copied into the recorded change or used for policy. An otherwise valid, authorized ticket or comment request that supplies spoofed `actor_kind` and `source_ref` still succeeds and records the authoritative principal/derived source reference.
  - **c3:** Write routes perform scope and `ActionTrustChange` checks in the specified order. An explicit `allow` rule does not satisfy the action's built-in `trust_changer` capability or target-project maintainer-binding requirement. Human cookie requests require same-origin CSRF and refresh the rolling cookie; read-only writes return `403 read_only`; consumer sessions never become host humans.
  - **c4:** Write responses include the sanitized updated target plus `trust_change`; history GET applies the exact ticket read gate, optional comment normalization/filter, returns `entries: []`, and never reveals another compartment or out-of-scope alias.
  - **c5:** Authoritative server principal attribution is passed to the hub; `X-Actor` and request JSON cannot spoof identity. Server tests prove 403/404 distinctions, explicit-rule precedence (including allow non-bypass for ordinary and insufficiently-bound tokens), cookie CSRF, read-only, token actor, bad IDs/bodies/no-op, history read policy, SSE reason/body omission, and successful authorized writes despite spoofed `actor_kind`/`source_ref` whose supplied values have no recorded or response effect.
- **Tests first:** Add route tests before handlers and run the focused `Trust(Change|History)` tests red.
- **Gate:** `go test -race ./internal/server -run 'Trust(Change|History)|TrustChanged'`.
- **Fence:** do not change `/v1/ui/*`, ticket/detail JSON, or existing ticket/comment PATCH request contracts.

### Task th-cli: Add `flapboard trust set|history`

- **After:** th-http
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Register `trust` in dispatch, root help, and `commandRegistry`, and add it to the multi-verb action-dispatch support if the current registry requires it for flags/help behavior.
  - **c2:** `trust set <ticket> [--comment <cid>] --trust <value> --reason <text> [--json]` validates required fields and normalized trust client-side, then calls exactly the ticket or comment POST route with a body that contains no caller-attributed fields.
  - **c3:** `trust history <ticket> [--comment <cid>] [--json]` calls the GET route. JSON is the API response; text is chronological and includes changed time, target, old→new trust, actor, source reference, and reason, with a clear empty-state message.
  - **c4:** A plain 404 from either dedicated route maps through `dedicatedRouteSkewError` to an upgrade message that says nothing was written; no fallback to PATCH or another route is attempted.
  - **c5:** CLI tests cover dispatch/help/schema discovery, set ticket/comment requests, validation, JSON/text/empty history, API errors, and old-hub skew for all three calls.
- **Tests first:** Add focused command tests and run only their names before implementation.
- **Gate:** `go test -race ./internal/cli -run 'CLI.*Trust|Trust.*CLI|TrustChange'`.
- **Fence:** no legacy command semantics or `policy` output changes.

### Task th-verify: Prove canonical round trip and the settled compatibility contract

- **After:** th-http, th-cli
- **Seat:** verify
- **Waits on questions:** none
- **Criteria:**
  - **c1:** One end-to-end test records multiple ticket and comment trust changes (including `old_trust: ""` and a rule actor), moves the ticket, deletes/reopens the SQLite index, and runs reindex; canonical trust values and `ListTrustHistory`/API history remain equivalent, including recorded and current ticket IDs.
  - **c2:** Failure and compatibility tests prove: target Markdown failure removes pending history and leaves SQLite unchanged; malformed history fails reindex; old binaries' ordinary ticket/comment/move rewrites preserve the sidecar; older-hub CLI skew writes nothing; existing ticket/comment/UI JSON remains unchanged.
  - **c3:** Security integration proves human/token success, all required refusals, cross-project 404s, read filtering, anti-spoofing (including successful spoofed `actor_kind`/`source_ref` requests with no attribution effect), explicit `allow` non-bypass for ordinary and insufficiently-bound tokens, and that SSE omits reason and bodies; changing trust alone triggers no publication gate or queued external action.
  - **c4:** Run formatting and the targeted race tests from all prior tasks, then the narrow reindex/route/CLI integration names. Do not run the unproved whole module suite as a pre-commit substitute.
- **Tests first:** The integration criteria are executable tests, not a manual-only proof.
- **Gate:** `gofmt -w` on changed Go files, `go test -race ./internal/model ./internal/store ./internal/config ./internal/policy ./internal/index ./internal/hub ./internal/server ./internal/cli -run 'Trust(Change|History|Changer|Changed)'`, followed by any task-specific focused command missed by that name pattern.
- **Fence:** if a named failure is outside the touched trust-history paths or reproduces on the base, report it as a trunk/tooling obstacle rather than fixing unrelated code.

## Delivery checks

- `git diff --check` is clean.
- `git status --short` contains only the paths required by the task set plus this companion plan only when the build workflow expects it to be delivered with the implementation; do not alter denied paths.
- No history is stored in SQLite as canonical truth and no existing `ticket.md` or `comments/*.md` file gains a history frontmatter key.
- A hub rollback leaves sidecars readable/preserved, and a schema-25 downgrade/re-upgrade can recover them through `flapboard reindex`.

## Definition of done

The design's §8.2 outcomes are all executable: canonical ticket and comment changes, reindex and move round-trip, policy/attribution/compartment isolation, event redaction, synchronous failure rollback, malformed-sidecar refusal, and loud old-hub skew. There is no fallback trust mutation path outside the store writer and no indirect promotion or publication side effect.

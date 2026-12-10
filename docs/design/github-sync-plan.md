---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
depends-on:
  - ./github-sync.md
---

# GitHub Sync Phase 2 — Companion Build Plan

**Status:** 2026-12-10. Ready to build against `c9d46de` (Phase 1 shipped in `f57a80f`, `187ab4e`, `08a7edf`).

> **Precedence.** [`github-sync.md`](./github-sync.md) (specifically [§5](./github-sync.md#5-phase-2-outbound---public-comment-outbox-approval-gate-and-gh-publishing)) owns all behavioral decisions, invariants, and state transitions. This plan translates Phase 2 into ordered implementation pieces and verification checks.

---

## 1. Scope and Acceptance Criteria

Phase 2 delivers:

1. `flapboard comment --public` and `POST /v1/tickets/{id}/comments` `visibility` support:
   - Defaults to `internal`; rejects invalid visibility values and rejects `visibility == "public"` on tickets where `external_ref.adapter != "github"` with HTTP `400`.
   - On GitHub-sourced tickets with `require_human_approval` true (default), persists `visibility: public` and `external_state: pending_approval`, and prints a CLI notice directing the operator to `/outbox`.
2. Host `gh` outbound publisher (`internal/sync/github`) over the existing injectable `Runner` interface:
   - Invokes `gh issue comment` or `gh pr comment` based on `external_ref.kind`.
   - Parses `external_url` and `#issuecomment-<id>` (`external_id`) from stdout with no automatic retries.
3. Host Web UI Outbox (`GET /outbox`, `/` banner, `/tickets/{id}` inline panel, `POST /ui/outbox/{ticket}/{cid}/approve`, `POST /ui/outbox/{ticket}/{cid}/reject`):
   - Approve & Post and Edit & Post publish via the host `gh` runner, persist `published`, `external_id`, `external_url`, `approved_by` (and any edited `body`) in canonical Markdown, reindex SQLite + FTS5, and redirect (`303 See Other`).
   - Reject (Convert to Internal) rewrites the comment to `visibility: internal`, `external_state: rejected` without deleting the body, reindexes, and redirects (`303 See Other`).
   - Under `--read-only`, POST routes return `403 Forbidden` via `readOnlyMiddleware` and Web UI templates render action buttons disabled with a read-only notice.
4. Comprehensive offline unit tests covering CLI `--public` guardrails, HTTP outbox endpoints (including `--read-only` and double-approve conflict), and mocked `gh` publishing.

---

## 2. File Map and Existing Code to Reuse

All paths are relative to the repository root (verified at `c9d46de`):

```text
internal/model/model.go            # Comment visibility/external fields & constants (Phase 1)
internal/store/store.go            # AddCommentRecord, marshalCommentMarkdown, atomic rewrites
internal/index/index.go            # UpdateCommentAndEvent, comments schema v12 (visibility, external_*)
internal/sync/github/github.go     # Runner interface, ExecRunner, repoRe, Adapter="github"
internal/hub/hub.go                # AddComment, AddCommentInput, SetCommentResolved, store+index+bus
internal/server/server.go          # handleAddComment, readOnlyMiddleware, Web UI routes (!DisableWebUI)
internal/web/embed.go              # //go:embed templates/* and static/*
internal/web/templates/outbox.html # New template for GET /outbox
internal/web/templates/board.html  # Pending External Outbox banner/nav indicator
internal/web/templates/ticket.html # Inline Pending External Outbox actions on pending/failed comments
internal/web/static/style.css      # Styling for outbox cards, edit form, disabled read-only actions
internal/cli/cli.go                # cmdComment (--public flag + pending_approval notice), cmdServe publisher wiring
```

---

## Tasks

### Task gs2-1: Model constants, canonical Markdown outbox updates, and SQLite outbox query

- **After:** none
- **Seat:** build
- **Criteria:**
  - **c1:** `internal/model/model.go` defines named constants for `pending_approval`, `published`, `rejected`, and `failed` external states alongside `VisibilityInternal` and `VisibilityPublic`.
  - **c2:** `internal/store/store.go` atomically updates a comment's `body`, `visibility`, `external_state`, `external_id`, `external_url`, and `approved_by` under the store mutex (`temp + rename`) and bumps `ticket.UpdatedAt`.
  - **c3:** `internal/index/index.go` updates all comment visibility/external fields and FTS5 in `UpdateCommentAndEvent`, adds `ListOutboxComments(scopeProject string)` returning `visibility = 'public' AND external_state IN ('pending_approval', 'failed')` ordered oldest-first, and preserves all fields across `flapboard reindex`.
  - **c4:** Unit tests in `internal/store/store_test.go` and `internal/index/index_test.go` cover canonical Markdown round-trip, outbox listing order, and `reindex` recovery.

### Task gs2-2: Outbound `gh` comment publisher via injectable `Runner`

- **After:** gs2-1
- **Seat:** build
- **Criteria:**
  - **c1:** `internal/sync/github/github.go` implements `PublishComment(ctx, ref, body)` over the existing injectable `Runner` interface, invoking `gh pr comment <number> --repo <owner/repo> --body <body>` for `ref.Kind == "pr"` and `gh issue comment <number> --repo <owner/repo> --body <body>` for issues.
  - **c2:** `PublishComment` parses the returned comment permalink as `ExternalURL` and extracts `#issuecomment-<id>` as `ExternalID` for inbound poll deduplication, rejects invalid `owner/repo#<number>` keys or empty bodies before invoking `gh`, and never automatically retries failed `gh` calls.
  - **c3:** Offline unit tests in `internal/sync/github/github_test.go` mock `Runner` and verify issue vs. PR dispatch, URL/`external_id` parsing, validation errors, and non-zero `gh` exit propagation.

### Task gs2-3: Hub `--public` visibility guardrails and outbox approve/reject coordination

- **After:** gs2-2
- **Seat:** build
- **Criteria:**
  - **c1:** `Hub.AddComment` accepts `Visibility` (`""` or `"internal"` default; `"public"` opt-in), rejects invalid visibility values, and rejects `visibility == "public"` on tickets where `external_ref.adapter != "github"`.
  - **c2:** On GitHub-sourced tickets with `visibility == "public"` and `require_human_approval` true (default), `Hub.AddComment` persists `visibility: public` and `external_state: pending_approval`; when `require_human_approval` is explicitly `false` and a publisher is configured, it persists `pending_approval` first and publishes immediately (updating to `published` or `failed`).
  - **c3:** `Hub.ApproveOutboxComment` and `Hub.RejectOutboxComment` guard against concurrent or already-settled actions with a per-comment in-flight lock (`ErrOutboxConflict`), invoke the injected publisher on approve (with optional edited `body` and `30s` timeout), record `published` (`external_id`, `external_url`, `approved_by`) or `failed` in canonical Markdown before SQLite/bus updates, and convert rejected drafts to `visibility: internal`, `external_state: rejected` without deleting content.
  - **c4:** Unit tests in `internal/hub/hub_test.go` cover local `--public` rejection, GitHub `pending_approval` queueing, approve/edit/reject transitions, `gh` failure → `failed`, and concurrent double-approve conflict.

### Task gs2-4: HTTP API `visibility`, Web UI Outbox routes/templates, and `--read-only` enforcement

- **After:** gs2-3
- **Seat:** build
- **Criteria:**
  - **c1:** `POST /v1/tickets/{id}/comments` in `internal/server/server.go` accepts `visibility`, defaults to `"internal"`, and returns HTTP `400` when `visibility == "public"` on non-GitHub tickets.
  - **c2:** Under `!s.opts.DisableWebUI`, the server exposes `GET /outbox` (`internal/web/templates/outbox.html`), a Pending External Outbox banner/badge on `/` (`board.html`), and inline Approve & Post / Edit & Post / Reject (Convert to Internal) controls on `/tickets/{id}` (`ticket.html`), backed by `POST /ui/outbox/{ticket}/{cid}/approve` (accepting optional edited `body`) and `POST /ui/outbox/{ticket}/{cid}/reject` redirecting (`303 See Other`) back after updating canonical Markdown and SQLite.
  - **c3:** Under `--read-only`, `POST /ui/outbox/{ticket}/{cid}/approve` and `POST /ui/outbox/{ticket}/{cid}/reject` return HTTP `403 Forbidden`, and the Web UI renders all Approve & Post, Edit & Post, and Reject controls disabled with a read-only notice.
  - **c4:** Unit tests in `internal/server/server_test.go` and `internal/web/embed_test.go` cover API `visibility` guardrails, `GET /outbox`, approve/edit/reject with mocked `gh` runner, canonical Markdown persistence of `external_id`/`external_url`/`approved_by`, conflict handling, and `--read-only` enforcement.

### Task gs2-5: CLI `flapboard comment --public` flag and `cmdServe` publisher wiring

- **After:** gs2-4
- **Seat:** build
- **Criteria:**
  - **c1:** `cmdComment` in `internal/cli/cli.go` adds `--public`, sends `"visibility": "public"` only when set, prints a clear Web UI approval notice (`/outbox`) when the returned comment has `external_state == "pending_approval"`, and surfaces the HTTP `400` error clearly on local tickets.
  - **c2:** `cmdServe` wires the host `github` publisher (`ExecRunner`) into `Hub` when not `--read-only`.
  - **c3:** Unit tests in `internal/cli/cli_test.go` verify `flapboard comment --public` queues `pending_approval` on GitHub-sourced tickets, prints the Web UI approval notice, errors on local tickets, and leaves default `flapboard comment` internal.

---

## 4. Verification Commands

Run targeted package tests during implementation and the full read-only CI gate before landing:

```bash
go test -timeout 60s ./internal/sync/github/... ./internal/store/... ./internal/index/... ./internal/hub/... ./internal/server/... ./internal/cli/... ./internal/web/...
just check-ci
```

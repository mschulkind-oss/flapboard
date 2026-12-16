---
status: accepted
stage: DECIDED
planning-actions: none
next: "Execute Tasks pr-1 through pr-6 in order"
depends-on:
  - ./github-pr-lifecycle.md
  - ./external-lifecycle.sm
---

# Transactional GitHub PR Lifecycle — Companion Build Plan

**Status:** 2026-12-13. Completed against the tree, written against `14511ac`.
**Design:** [`github-pr-lifecycle.md`](./github-pr-lifecycle.md).

> **Precedence.**
> 1. **The design doc wins on behavior.** If this plan implies different behavior, this plan is wrong.
> 2. **The tree wins on fact (cosmetic drift only).** Follow moved lines or renamed helpers and note them in the commit and report.
> 3. **This plan is advice and is the first thing to be wrong.** Never twist code to match the plan.
> 4. **Stop and report; do not commit** if a predicted red test fails to fail as predicted, a named file is dirty with unrelated work, a named symbol is gone, the fix needs a file outside the task's fence, or an unrelated gate fails.

---

## Map

| Path | Change |
| :--- | :--- |
| [`external-lifecycle.sm`](./external-lifecycle.sm) | Add PR states (`review_ready`, `waiting_author`, `outbox_pending`) and PR transition events |
| `internal/lifecycle/lifecycle.go` | Regenerated from [`external-lifecycle.sm`](./external-lifecycle.sm) via `statemap gen --go` |
| `internal/model/model.go` | Add `"pr"` to `DefaultKinds`; add `HeadSHA`, `CISHA`, `Direction` to `ExternalRef`; add `PRAction` struct + validation; add `AutoPostNonApprovingCommentsOrgs` to `PolicyConfig` |
| `internal/store/pr_actions.go` | `new` — atomic YAML persistence for `PRAction` records (`<store>/.pr_actions/PA-<N>.yaml`) |
| `internal/index/index.go` | Bump SQLite schema to index `pr_actions` and query `head_sha`/`ci_sha`/`direction` |
| `internal/config/config.go` | Add `GitHubPRDiscoveryConfig` (`outgoing` / `review_requested` org/repo allowlist, target project routing) under `GitHubOrgSyncConfig` |
| `internal/policy/policy.go` | Add PR action constants + opt-in preset to auto-post non-approving comments on internal orgs |
| `internal/hub/external.go` | Detect `head_sha` changes in `refreshExternalTicket`, emit `ticket.updated` (`reason: head_sha_changed`), and stale pending `PRAction`s |
| `internal/hub/outbox_gates.go` | Wire new `statemap` PR lifecycle handlers (`hubLifecycleHandlers`) |
| `internal/hub/pr_track.go` | `new` — `TrackPRByURL` one-off PR tracking helper |
| `internal/hub/pr_actions.go` | `new` — `ProposePRAction`, `ApprovePRAction` (`409 head_sha_changed` check), `RejectPRAction`, and `PRMutator` interface |
| `internal/sync/github/github.go` | Populate `HeadSHA`/`CISHA`/`Direction`, sync `pulls/{n}/comments` & `pulls/{n}/reviews` with `path:line` `source_ref`, add allowlisted `author:@me` & `review-requested:@me` search polling |
| `internal/sync/github/pr_mutations.go` | `new` — `PRMutator` implementation (`SubmitReview`, `MergePR` with `sha`, `ClosePR`, `ApproveForkCI`, `CreatePR`) |
| `internal/server/pr_actions.go` | `new` — `/v1/tickets/{id}/pr-actions`, `/v1/prs/track`, and human-gated `/ui/outbox/pr-actions/{id}/approve|reject` |
| `internal/server/server.go` | Register PR action & `/v1/prs/track` routes; include `PRAction`s in `handleWebOutbox` |
| `internal/web/embed.go` | Populate PR direction/SHA/CI fields and `PRAction` view models for templates |
| `internal/web/templates/outbox.html` | Render SHA-pinned PR action cards (`Submit Review`, `Merge`, `Close`, `Approve CI`, `Create PR`) + stale SHA notice |
| `internal/web/templates/ticket.html` | Display PR `direction`, short `head_sha`, `ci_status`, and inline comment `source_ref` (`path:line`) |
| `internal/web/templates/board.html` | Show PR direction / CI status badge on PR cards |
| `internal/cli/pr.go` | `new` — `flapboard pr track <url>` and `flapboard pr <review|merge|close|approve-ci|create>` |
| `internal/cli/cli.go` | Render `direction`, short `head_sha`, `ci_status`, `external_state`, and `source_ref` in `flapboard show`; register `pr` subcommand |

---

## Reuse

- `internal/sync/github/github.go`:
  - `Syncer.pages` / `Syncer.pagesWithETags` (`~line 761`) for paginated GitHub API calls and `ETag` caching.
  - `Syncer.getJSON` (`~line 574`), `Syncer.ciStatus` (`~line 591`), `Syncer.reviewDecision` (`~line 644`), and `Syncer.Runner` (`ExecRunner` + fake test runner).
  - `Publisher.CreateIssue` / `Publisher.CloseIssue` (`~line 1066-1102`) for `gh` CLI validation and non-retry error wrapping.
- `internal/hub/external.go`: `Hub.UpsertExternalTicket` (`~line 39`), `Hub.refreshExternalTicket` (`~line 131`), and `Hub.ImportExternalComment` (`~line 215`).
- `internal/hub/hub.go`: `tryAcquireOutboxLock` / `releaseOutboxLock` (`~line 299`) and `ErrOutboxConflict` (`~line 28`) for in-flight outbox concurrency.
- `internal/store/policy_proposals.go`: atomic YAML persistence pattern (`CreatePolicyProposal` / `GetPolicyProposal` / `UpdatePolicyProposal`) — mirror this for `internal/store/pr_actions.go`.
- `internal/server/server.go` & `internal/server/outbox_gates.go`: `humanGatedWebRoute`, `s.outboxHumanActor(r)`, and `s.writeOutboxGateError(w, err)`.
- `internal/cli/cli.go`: `externalBanner` (`~line 2241`) and `commentProvenanceBadge`.

---

## House Style

- **Additive backwards-compatible changes:** Every YAML, JSON, SQLite, HTTP, and CLI change must remain readable by older binaries during bridge releases.
- **Write ordering:** Acquire the store mutex and atomically write canonical Markdown/YAML (`temp file + rename`) *before* updating SQLite and calling `h.bus.TryPub`.
- **Goldfish CLI:** New `flapboard pr` subcommands must support `--json`, return structured errors, and provide self-teaching `--help`.

---

## Traps

- **`"pr"` is missing from `model.DefaultKinds` (`internal/model/model.go:316`):** Currently `Syncer.upsert` (`internal/sync/github/github.go:675`) passes `"pr"`, which fails `AllowedKinds` and silently falls back to `"bug"`. Add `"pr"` to `DefaultKinds` in `pr-1` first.
- **`refreshExternalTicket` equality (`internal/hub/external.go:139-145`):** Compares `*existing.ExternalRef` and `newRef` after zeroing `SyncedAt`. Adding `HeadSHA`, `CISHA`, and `Direction` to `ExternalRef` automatically triggers an update on `head_sha` change while keeping idle polls no-op.
- **Conditional `ETag` sorting (`internal/sync/github/github.go:756-760`):** `pagesWithETags(..., conditional=true)` is only sound for `sort=updated&direction=desc` endpoints. Never pass `conditional=true` for ascending comment endpoints or Search API queries.
- **`statemap` CI drift check (`Justfile:186-187`):** `just lint-ci` runs `statemap check` and `statemap gen --go --check`. Always regenerate `internal/lifecycle/lifecycle.go` in the same commit that edits `docs/design/external-lifecycle.sm`.
- **Embedded templates (`internal/web/embed.go`):** Templates are compiled via `//go:embed`. Run `go test -race -timeout 60s ./internal/web/...` after any template edit.

---

## Tasks

### Task pr-1: Model, Store, Index & `statemap` PR Lifecycle

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - One PR entity across `incoming`, `outgoing`, and `review_requested` directions sharing `kind: pr` ([`github-pr-lifecycle.md`](./github-pr-lifecycle.md#3-three-pr-directions-and-routing)).
  - `ExternalRef` persists `head_sha`, `ci_sha`, and `direction`; existing PR tickets without `head_sha` populate it on the next poll without migration ([§4.2](./github-pr-lifecycle.md#42-inline-review-threads-and-head_sha-tracking), [§5](./github-pr-lifecycle.md#5-edge-cases-failure-modes-concurrency-and-defaults)).
  - PR lifecycle states (`ReviewReady`, `WaitingAuthor`, `OutboxPending`) and SHA-pinned transitions extend [`external-lifecycle.sm`](./external-lifecycle.sm) ([§4](./github-pr-lifecycle.md#4-transactional-pr-lifecycle-and-head_sha-pinning)).
- **Preconditions:** Clean worktree at base commit; stop and report if `statemap` is unavailable or `internal/model/model.go` has unrelated dirty changes.
- **Tests first:**
  - `internal/model/model_test.go`: `TestExternalRefPRFieldsYAMLRoundTrip` (`HeadSHA`, `CISHA`, `Direction`), `TestDefaultKindsIncludesPR`, `TestPRActionValidation` (rejects empty `head_sha` on SHA-pinned actions, rejects invalid merge strategy).
  - `internal/store/pr_actions_test.go`: `TestPRActionStoreCRUDAndStaleInvalidation`.
  - `internal/lifecycle/lifecycle_test.go`: transitions for `review_ready`, `waiting_author`, `outbox_pending` including `head_sha_changed -> waiting_author`.
  - Red command: `go test -race -timeout 60s ./internal/model/... ./internal/store/... ./internal/lifecycle/... ./internal/hub/...`
- **Change:**
  - [`external-lifecycle.sm`](./external-lifecycle.sm) & `internal/lifecycle/lifecycle.go`: add `review_ready`, `waiting_author`, `outbox_pending` states and PR events/transitions; regenerate via `statemap gen --go --out internal/lifecycle/lifecycle.go docs/design/external-lifecycle.sm`.
  - `internal/hub/outbox_gates.go`: update `hubLifecycleHandlers` (`~line 78, 161`) to implement the new `lifecycle.Handlers` methods (`internal/lifecycle/lifecycle.go:176`) so `internal/hub` compiles cleanly.
  - `internal/model/model.go`: add `"pr"` to `DefaultKinds`; add `HeadSHA`, `CISHA`, `Direction` (`yaml:"...,omitempty" json:"...,omitempty"`) to `ExternalRef`; define `PRAction` (`ID`, `TicketID`, `Type` [`reply`|`review`|`merge`|`close`|`approve_ci`|`create_pr`], `HeadSHA`, `Status` [`pending_approval`|`published`|`failed`|`rejected`|`stale`], `ReviewEvent`, `MergeMethod`, `Body`, `Repo`, `BaseBranch`, `HeadBranch`, `Title`, `CreatedBy`, `ApprovedBy`, `Error`, `CreatedAt`, `UpdatedAt`).
  - `internal/store/pr_actions.go` (new): atomic CRUD under `<store>/.pr_actions/PA-<N>.yaml` (cheap choice: mirror `policy_proposals.go`).
  - `internal/index/index.go`: index `pr_actions` table and rebuild it in `Reindex`.
- **Gates:**
  - `statemap check docs/design/external-lifecycle.sm`
  - `statemap gen --go --check --out internal/lifecycle/lifecycle.go docs/design/external-lifecycle.sm`
  - `go test -race -timeout 60s ./internal/model/... ./internal/store/... ./internal/index/... ./internal/lifecycle/... ./internal/hub/...`
- **Fences:** Do not touch `internal/sync/github/`, `internal/server/`, `internal/web/`, or `internal/cli/`.
- **Commit message:** `feat(lifecycle): add PR states, ExternalRef head_sha/direction, and PRAction store`
- **Report:** Red test output, `statemap` check output, and green gate output.
- **Criteria:**
  - **c1:** [`external-lifecycle.sm`](./external-lifecycle.sm), regenerated `internal/lifecycle/lifecycle.go`, and `hubLifecycleHandlers` in `internal/hub/outbox_gates.go` pass `statemap check` and `statemap gen --go --check` and compile cleanly.
  - **c2:** `model.DefaultKinds` includes `"pr"`, `ExternalRef` persists `HeadSHA`/`CISHA`/`Direction`, `PRAction` CRUD + SQLite indexing work, and all targeted package tests pass.

### Task pr-2: GitHub Sync — `head_sha` Pinning, `direction`, & Inline Review Threads

- **After:** pr-1
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `internal/sync/github` is the sole writer of `head_sha`, `ci_sha`, `ci_status`, `review_decision`, and mirrored inline comments ([§4.1](./github-pr-lifecycle.md#41-pure-lifecycle-vs-effectful-github-shell-and-one-writer-ownership)).
  - Polls `pulls/{n}/comments` and `pulls/{n}/reviews` (`100`/page), storing `path:line` in `source_ref` and waking watchers on new entries ([§4.2](./github-pr-lifecycle.md#42-inline-review-threads-and-head_sha-tracking)).
  - When `head_sha` changes, Flapboard updates the ticket, emits `ticket.updated` with `reason: head_sha_changed`, and marks any pending SHA-pinned `PRAction`s `stale` ([§4.2](./github-pr-lifecycle.md#42-inline-review-threads-and-head_sha-tracking)).
- **Preconditions:** `pr-1` landed; `internal/sync/github/github.go` clean.
- **Tests first:**
  - `internal/sync/github/github_test.go`: `TestSyncPullsPopulatesHeadSHAAndCISHA`, `TestSyncPullsHeadSHAChangeEmitsReasonAndStalesOutbox`, `TestSyncInlineReviewCommentsAndReviewsSourceRef` (verifies `path/to/file.go:42` in `Comment.SourceRef` and deduplication by `ExternalID`).
  - Red command: `go test -race -timeout 60s ./internal/sync/github/... ./internal/hub/... -run "TestSyncPulls|TestSyncInline"`
- **Change:**
  - `internal/sync/github/github.go`: in `upsertPull`, set `ExternalRef.HeadSHA = it.Head.SHA`, `ExternalRef.CISHA = it.Head.SHA`, `ExternalRef.Direction = "incoming"` (when unset), and `Context["ci_sha"] = it.Head.SHA`. Add `syncPullReviewComments` (`repos/{repo}/pulls/comments?per_page=100&sort=created&direction=asc&since=...`) and `syncPullReviewBodies` (`repos/{repo}/pulls/{n}/reviews?per_page=100`) calling `Hub.ImportExternalComment` with `SourceRef: fmt.Sprintf("%s:%d", c.Path, line)`.
  - `internal/hub/external.go`: in `refreshExternalTicket`, detect `oldHeadSHA != "" && newRef.HeadSHA != "" && oldHeadSHA != newRef.HeadSHA`; set `Payload["reason"] = "head_sha_changed"` on `ticket.updated` and mark pending `PRAction`s for that ticket `stale`.
- **Gates:** `go test -race -timeout 60s ./internal/sync/github/... ./internal/hub/...`
- **Fences:** Do not touch `internal/server/`, `internal/web/`, or `internal/cli/`.
- **Commit message:** `feat(github-sync): track head_sha, stale outbox on push, and sync inline PR reviews`
- **Report:** Red run, green gate output, and whether any existing `github_test.go` fixtures needed `Head.SHA` or `pulls/comments` stubs.
- **Criteria:**
  - **c1:** `upsertPull` populates `HeadSHA`, `CISHA`, and `Direction`, and `syncPullReviewComments` / `syncPullReviewBodies` mirror inline review comments with `path:line` `SourceRef`s.
  - **c2:** `head_sha` changes emit `ticket.updated` with `reason: head_sha_changed` and mark pending SHA-pinned `PRAction`s `stale`.

### Task pr-3: Allowlisted PR Discovery (`outgoing` & `review_requested`) + `flapboard pr track`

- **After:** pr-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `outgoing` (`author:@me`) and `review_requested` (`review-requested:@me`) discovery is scoped by an explicit org/repo allowlist in `config.yaml` (with optional `*` wildcard per host), plus `flapboard pr track <url>` for one-offs ([OQ-PR1](./github-pr-lifecycle.md#OQ-PR1)).
  - Honors full `Retry-After` / quota-reset windows via the live-quota `Governor` (`internal/sync/github/budget.go`, `maxRateLimitBackoff = maxPause = 65m`) without dropping state ([§5](./github-pr-lifecycle.md#5-edge-cases-failure-modes-concurrency-and-defaults), [D4](./github-pr-lifecycle.md#9-decision-ledger)).
- **Preconditions:** `pr-2` landed.
- **Tests first:**
  - `internal/config/config_test.go`: `TestGitHubPRSearchAllowlistValidation` (org/repo patterns, `*` wildcard, `review_requested` target project).
  - `internal/sync/github/github_test.go`: `TestSyncPRSearchOutgoingAndReviewRequestedAllowlist` (verifies query scoping and `direction` assignment), `TestSyncRetryAfterPausesForTheFullWindow` (verifies a `3600s` `Retry-After` pauses for the full hour within the `maxPause = 65m` cap).
  - `internal/hub/pr_track_test.go`: `TestTrackPRByURL` (parses `https://github.com/<owner>/<repo>/pull/<n>`, fetches via runner, upserts with `direction`).
  - Red command: `go test -race -timeout 60s ./internal/config/... ./internal/sync/github/... ./internal/hub/... -run "TestGitHubPRSearch|TestSyncPRSearch|TestSyncRetryAfter|TestTrackPRByURL"`
- **Change:**
  - `internal/config/config.go`: add `GitHubPRDiscoveryConfig` under `GitHubOrgSyncConfig` (`Allowlist []string`, `OutgoingProject string`, `ReviewRequestedProject string`, `PollInterval string`).
  - `internal/sync/github/github.go`: add `syncPRSearch` polling `search/issues?q=is:pr+is:open+author:@me...` and `review-requested:@me...` constrained to allowlist entries; hydrate PR details via `repos/{repo}/pulls/{n}` and `upsertPullWithDirection` with `direction`; honor `Retry-After` headers through `rateLimitBackoff` / `Governor` (`maxRateLimitBackoff = maxPause = 65m`) into `st.nextAt` backoff.
  - `internal/hub/pr_track.go` (new): add `TrackPRByURL(ctx, url, project, direction, actor)` using `Syncer` / `PRFetcher` seam.
- **Gates:** `go test -race -timeout 60s ./internal/config/... ./internal/sync/github/... ./internal/hub/...`
- **Fences:** Do not touch `internal/hub/pr_actions.go`, `internal/model/model.go`, `internal/policy/`, `internal/web/`, or `internal/server/outbox_gates.go`.
- **Commit message:** `feat(github-sync): add allowlisted outgoing/review_requested PR discovery and track helper`
- **Report:** Red run and green gate output.
- **Criteria:**
  - **c1:** `GitHubPRDiscoveryConfig` validates allowlist patterns and target projects, and `syncPRSearch` polls allowlisted `outgoing` and `review_requested` PRs honoring full `Retry-After` / quota-reset windows via `Governor` (`maxRateLimitBackoff = maxPause = 65m`).
  - **c2:** `TrackPRByURL` in `internal/hub/pr_track.go` parses a PR URL, fetches it via the runner seam, and upserts it with the requested `direction`.

### Task pr-4: Policy Rules & SHA-Pinned `PRMutator` Execution

- **After:** pr-1
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Human-gate all outbound PR actions (`Reply`, `Submit Review`, `Merge`, `Close PR`, `Approve CI`, `Create PR`) by default, with an opt-in policy preset to auto-post non-approving comments on configured internal orgs ([OQ-PR2](./github-pr-lifecycle.md#OQ-PR2)).
  - Agent pushes feature branch via its own `git` broker; `/outbox` gates only `gh pr create` and links the resulting PR URL/number ([OQ-PR3](./github-pr-lifecycle.md#OQ-PR3)).
  - Merge passes `sha` to GitHub's merge API and is disallowed while `pr_draft` is true or `ci_status != success` (unless explicitly overridden). Failed `Merge` / `Create PR` transitions to `failed` with verbatim error and never auto-retries ([§4.3](./github-pr-lifecycle.md#43-structured-outbox-pr-actions), [§5](./github-pr-lifecycle.md#5-edge-cases-failure-modes-concurrency-and-defaults)).
- **Preconditions:** `pr-1` landed.
- **Tests first:**
  - `internal/policy/policy_test.go`: `TestPRMutationDefaultHumanGateAndInternalCommentPreset`.
  - `internal/sync/github/pr_mutations_test.go`: `TestPRMutatorMergePassesSHAAndRejectsStale409`, `TestPRMutatorCreatePRLinksURL`, `TestPRMutatorSubmitReviewAndApproveCI`.
  - `internal/hub/pr_actions_test.go`: `TestApprovePRActionRejectsStaleHeadSHA409`, `TestProposeMergeRejectsDraftPR`, `TestFailedMergeNeverAutoRetries`.
  - Red command: `go test -race -timeout 60s ./internal/model/... ./internal/policy/... ./internal/sync/github/... ./internal/hub/... -run "TestPRMutator|TestApprovePRAction|TestProposeMerge|TestPRMutationDefault"`
- **Change:**
  - `internal/model/model.go`: add `AutoPostNonApprovingCommentsOrgs []string` (`yaml:"auto_post_non_approving_comments_orgs,omitempty" json:"auto_post_non_approving_comments_orgs,omitempty"`) to `PolicyConfig` (`~line 193`).
  - `internal/policy/policy.go`: add `ActionGatePRReview`, `ActionGatePRMerge`, `ActionGatePRClose`, `ActionGatePRApproveCI`, `ActionGatePRCreate`; evaluate `AutoPostNonApprovingCommentsOrgs` on `model.PolicyConfig`.
  - `internal/sync/github/pr_mutations.go` (new): implement `hub.PRMutator` using `Runner` (`gh api PUT repos/{repo}/pulls/{n}/merge -f sha=... -f merge_method=...`, `gh api POST repos/{repo}/pulls/{n}/reviews`, `gh pr close`, `gh api POST repos/{repo}/actions/runs/{id}/approve` or workflow approval, `gh pr create`).
  - `internal/hub/pr_actions.go` (new): add `ProposePRAction`, `ApprovePRAction` (using `tryAcquireOutboxLock`, verifying `action.HeadSHA == ticket.ExternalRef.HeadSHA` -> `ErrStaleHeadSHA`, transitioning via `lifecycle`), and `RejectPRAction`.
- **Gates:** `go test -race -timeout 60s ./internal/model/... ./internal/policy/... ./internal/sync/github/... ./internal/hub/...`
- **Fences:** Do not touch `internal/hub/pr_track.go`, `internal/config/`, `internal/web/`, or `internal/cli/`.
- **Commit message:** `feat(pr): add SHA-pinned PRMutator, outbox PR actions, and PR policy defaults`
- **Report:** Red run and green gate output.
- **Criteria:**
  - **c1:** All outbound PR actions default to `require_human`, with the opt-in `AutoPostNonApprovingCommentsOrgs` preset in `model.PolicyConfig` / `internal/policy` for non-approving comments.
  - **c2:** `PRMutator` and `hub.ProposePRAction`/`ApprovePRAction`/`RejectPRAction` enforce `head_sha` pinning, draft-PR merge guards, and non-retrying `failed` transitions.

### Task pr-5: Server API & Web UI for PR Lifecycle and `/outbox` Gates

- **After:** pr-2, pr-3, pr-4
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - All human-gated `/ui/outbox/pr-actions/*` routes require `flapboard_human_session` + CSRF (`403 human_approval_required` otherwise).
  - Stale `head_sha` returns `409 head_sha_changed` and displays a clear stale notice in `/outbox` ([§5](./github-pr-lifecycle.md#5-edge-cases-failure-modes-concurrency-and-defaults)).
  - `ticket.html` shows inline `source_ref` (`path:line`), `direction`, short `head_sha`, and `ci_status` ([§8](./github-pr-lifecycle.md#8-what-done-looks-like)).
- **Preconditions:** `pr-2`, `pr-3`, and `pr-4` landed.
- **Tests first:**
  - `internal/server/pr_actions_test.go`: `TestPRActionAPICreateApproveStale409`, `TestPRActionOutboxRequiresHumanCookie403`, `TestTrackPRAPIEndpoint`.
  - `internal/web/github_badges_test.go`: `TestTicketAndOutboxRenderPRDirectionSHACIAndSourceRef`.
  - Red command: `go test -race -timeout 60s ./internal/server/... ./internal/web/... -run "TestPRAction|TestTrackPR|TestTicketAndOutboxRenderPR"`
- **Change:**
  - `internal/server/pr_actions.go` (new) & `internal/server/server.go`: add `POST /v1/tickets/{id}/pr-actions`, `GET /v1/outbox/pr-actions`, `POST /v1/prs/track`, and `humanGatedWebRoute` handlers `POST /ui/outbox/pr-actions/{id}/approve` and `/reject` mapping `hub.ErrStaleHeadSHA` to `409 head_sha_changed`.
  - `internal/web/embed.go`, `outbox.html`, `ticket.html`, `board.html`: add PR action cards (Approve/Reject/Edit + stale SHA banner) and PR direction/SHA/CI/`source_ref` badges.
- **Gates:** `go test -race -timeout 60s ./internal/server/... ./internal/web/...`
- **Fences:** Do not touch `internal/cli/` or `internal/sync/github/`.
- **Commit message:** `feat(server,web): add PR action API and SHA-pinned /outbox PR UI`
- **Report:** Red run and green gate output.
- **Criteria:**
  - **c1:** `/v1/tickets/{id}/pr-actions`, `/v1/outbox/pr-actions`, `/v1/prs/track`, and human-gated `/ui/outbox/pr-actions/{id}/approve|reject` enforce human cookies and return `409 head_sha_changed` on stale SHAs.
  - **c2:** `/outbox`, `ticket.html`, and `board.html` render PR action cards, stale SHA notices, `direction`, short `head_sha`, `ci_status`, and inline `source_ref`s.

### Task pr-6: CLI (`flapboard pr`, `flapboard show`) & End-to-End Integration

- **After:** pr-3, pr-5
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `flapboard show <id>` displays `direction`, short `head_sha`, `ci_status`, `external_state`, and inline review comments with `path:line` `source_ref`s ([§8](./github-pr-lifecycle.md#8-what-done-looks-like)).
  - Pushing a new commit wakes `flapboard watch` with `reason: head_sha_changed`, and clicking a queued `/outbox` Merge/Review returns `409 head_sha_changed` ([§8](./github-pr-lifecycle.md#8-what-done-looks-like)).
- **Preconditions:** `pr-3` and `pr-5` landed.
- **Tests first:**
  - `internal/cli/pr_test.go`: `TestCLIShowPRFieldsAndSourceRef`, `TestCLIPRTrackAndProposeActions`, `TestE2EForcePushWakesWatchAndInvalidatesOutboxMerge409`.
  - Red command: `go test -race -timeout 60s ./internal/cli/... -run "TestCLIShowPR|TestCLIPR|TestE2EForcePush"`
- **Change:**
  - `internal/cli/pr.go` (new) & `internal/cli/cli.go`: add `flapboard pr track <url>` and `flapboard pr <review|merge|close|approve-ci|create>` calling the server API; update `flapboard show` output to render `direction`, short `head_sha`, `ci_status`, and comment `source_ref`s.
- **Gates:**
  - `go test -race -timeout 60s ./internal/cli/...`
  - `just check-ci`
- **Fences:** None — final integration slice.
- **Commit message:** `feat(cli): add flapboard pr commands, show PR fields, and E2E SHA-pinning test`
- **Report:** Red run, green `just check-ci` output, and any plan drift discovered during implementation.
- **Criteria:**
  - **c1:** `flapboard pr track <url>` and `flapboard pr <review|merge|close|approve-ci|create>` work via the server API, and `flapboard show` renders PR metadata and inline `source_ref`s.
  - **c2:** `TestE2EForcePushWakesWatchAndInvalidatesOutboxMerge409` and `just check-ci` pass.

---

## Ships with

- **Tests by level and case:**
  - Unit: `ExternalRef` YAML round-trip, `PRAction` validation, `statemap` transitions, policy preset evaluation, `Retry-After` full-window pause (`maxPause = 65m` cap), draft-PR merge guard.
  - Integration: `TestE2EForcePushWakesWatchAndInvalidatesOutboxMerge409` in `internal/cli/pr_test.go` (poller observes new `head_sha` -> `flapboard watch` wakes with `reason: head_sha_changed` -> stale `/outbox` Merge returns `409 head_sha_changed`).
- **Tests that must change with behavior:** Any test in `internal/model/model_test.go` or `internal/config/config_test.go` asserting the exact length or contents of `model.DefaultKinds` must be updated to include `"pr"`, not weakened.
- **Docs & CLI help:** Update `flapboard pr --help` and `flapboard show --help` in `internal/cli/`; update `docs/reference/` after all 6 tasks land when graduating [`github-pr-lifecycle.md`](./github-pr-lifecycle.md).
- **Cheap and yours:** `PRAction` YAML directory layout (`<store>/.pr_actions/` vs per-ticket subdir), exact CSS badge styling in `internal/web/templates/`.
- **Stop and ask:** Any change that would auto-retry failed `Merge`/`Create PR` calls, bypass `human_approval_required`, or invoke `tillr` from Flapboard.

---

## Don't

- **Don't invoke `tillr` or `pr-triage` from Flapboard** — violates P1 ([`github-pr-lifecycle.md`](./github-pr-lifecycle.md#1-verdict-and-core-principles)).
- **Don't create standalone tickets per CircleCI / Actions run** — CI is strictly PR-attached on `ci_status` and `ci_sha` (P3).
- **Don't auto-retry failed `Merge` or `Create PR` calls** — record verbatim error in `PRAction.Error` and require human action ([§5](./github-pr-lifecycle.md#5-edge-cases-failure-modes-concurrency-and-defaults)).

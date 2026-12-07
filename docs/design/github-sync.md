---
status: draft
owner: mschulkind
---

# Opt-in Two-Way GitHub Issues & Pull Requests Sync

## Problem & Goals

Today, `flapboard` handles cross-workspace internal tickets cleanly, while external **GitHub Issues** and **Pull Requests** live separately on GitHub. We want `flapboard` to act as a single triage concourse for both internal agent feedback and incoming external GitHub Issues & PRs — **without ever risking an accidental public post from an agent**.

### Core Invariants

1. **GitHub-sourced only:** Two-way sync applies **exclusively** to tickets whose `external_ref.adapter == "github"`. Local tickets filed inside Flapboard never push to GitHub.
2. **Opt-in per project, host-side only:** Sync is configured per adopted project in `project.yaml` (or host `config.yaml`) and runs on the **host daemon** using existing host `gh` CLI credentials. Jailed agents never hold GitHub write tokens for Flapboard sync.
3. **Zendesk-style internal-by-default visibility:**
   - Every comment on a GitHub-sourced ticket defaults to **`visibility: internal`** (amber/tinted internal note in the Web UI, never sent to GitHub).
   - Posting externally requires explicit **`--public`** intent (`visibility: public`), which **never posts directly from an agent** in Phase 1 — instead it lands in a **Pending External Outbox** with status `pending_approval`.
4. **Human-in-the-loop gate on the existing Web UI:**
   - The host Web UI (`http://127.0.0.1:8311/`) surfaces an **External Outbox** banner/view showing exact target repo, Issue/PR `#number`, rendered Markdown preview, and **Approve & Post**, **Edit & Post**, or **Reject (Convert to Internal)** actions.
   - Only after the human approves does the host daemon invoke `gh` to post the comment/review/state change to GitHub and mark the comment `published` with its GitHub comment URL.

## Scope: Both Issues AND Pull Requests

External contributors open both **Issues** and **Pull Requests**. Flapboard syncs both into the opted-in project:

| GitHub Object | Flapboard `kind` | Extra `context` / `external_ref` Metadata |
|---|---|---|
| GitHub Issue (`#42`) | `bug` / `feature` / `question` / `discussion` (mapped from labels, default `discussion`) | `external_ref.key: "owner/repo#42"`, `external_ref.url`, author login, labels |
| GitHub Pull Request (`#43`) | `pr` (automatically permitted when GitHub PR sync is enabled) | `external_ref.key: "owner/repo#43"`, `pr_head`, `pr_base`, `pr_draft`, `ci_status`, `review_decision`, diff stats (`+add/-del`) |

### Triage Workflow for Incoming PRs

1. Host sync polls opted-in repos via `gh api` (conditional requests with `ETag` / `If-None-Match` so idle polling costs zero rate-limit quota).
2. A new external PR `#43` arrives as `<PROJECT>-<N>-<slug>` with `kind: pr`, `status: open`, and an unmistakable **`[GITHUB PR #43]`** badge in both CLI and Web UI.
3. Workspace agents wake via `flapboard watch --project <slug> --once --json`, inspect the PR locally, and discuss findings in **internal** comments (`visibility: internal` — safe for candid code review notes, security checks, and triage decisions).
4. When ready to respond to the contributor, the agent drafts an external reply with `flapboard comment <ID> --public --body "..."` (clearly marked `PENDING HUMAN APPROVAL`).
5. The human reviews the draft in Flapboard's Web UI Outbox, tweaks wording if desired, and clicks **Approve & Post** → host daemon posts via `gh pr comment` / `gh issue comment` and records the published URL in canonical Markdown.

## Canonical Markdown Representation

Canonical Markdown files remain the single source of truth (`docs/design/founding.md`):

- **Ticket frontmatter** already supports `external_ref`:
  ```yaml
  external_ref:
    adapter: github
    key: mschulkind-oss/flapboard#43
    url: https://github.com/mschulkind-oss/flapboard/pull/43
    kind: pr # issue | pr
    etag: W/"..."
    synced_at: 2026-12-07T07:00:00Z
  ```
- **Comment frontmatter** adds optional visibility & outbox fields (omitted for normal local internal comments):
  ```yaml
  visibility: internal # internal (default) | public
  external_state: ""   # "" | pending_approval | published | rejected | failed
  external_id: ""      # GitHub comment ID once published
  external_url: ""     # GitHub permalink once published
  approved_by: ""      # human actor who approved publication
  ```

## Per-Project Opt-In Configuration

In `<store>/<project>/project.yaml`:

```yaml
sync:
  github:
    enabled: true
    repo: mschulkind-oss/flapboard   # defaults to project.repo
    issues: true
    pull_requests: true
    poll_interval: 60s
    require_human_approval: true     # default true; cannot be disabled by jailed agents
```

## Safety & UX Guardrails

- **CLI guardrails:**
  - `flapboard show <ID>` displays a bold **`[EXTERNAL: github owner/repo#43]`** header banner and prefixes every comment with `[INTERNAL]` or `[PUBLIC · PUBLISHED]` / `[PUBLIC · PENDING APPROVAL]`.
  - `flapboard comment` **always** defaults to `internal`. Passing `--public` on a non-GitHub ticket is rejected with an error. Passing `--public` on a GitHub ticket prints `Queued for human approval in Flapboard Web UI` (never silently posts).
- **Web UI guardrails (Zendesk pattern):**
  - Internal comments render with a warm subtle **"Internal note — not visible on GitHub"** tint/badge.
  - Public comments render with a distinct crisp border + **"Public on GitHub ↗"** (or **"Pending Approval"** with Approve / Edit / Reject controls).
  - Outbox approval endpoints (`POST /ui/outbox/{ticket}/{cid}/approve|reject`) are only active on the loopback host daemon (disabled under `--read-only`).

## Phased Rollout

1. **Phase 1 — Inbound Sync + Internal Triage:** Opt-in host poller (`gh api` + `ETag`) syncing GitHub Issues & PRs into canonical Markdown with `[EXTERNAL]` banners and internal-only comments.
2. **Phase 2 — Outbox & Human-in-the-Loop Publishing:** `--public` comment drafting, Web UI Outbox approval queue, and `gh issue comment` / `gh pr comment` publishing with idempotent `external_id` tracking.
3. **Phase 3 — PR Review Actions & State Sync:** Optional human-approved label/close/reopen and PR review submission (`APPROVE` / `REQUEST_CHANGES`).

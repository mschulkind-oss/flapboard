---
title: "Ticket and comment trust changes live in append-only Markdown sidecars"
status: accepted
stage: DECIDED
owner: mschulkind
next: "Implement canonical trust-change history and reindex round-trip tests in internal/model, internal/store, internal/index, internal/policy, internal/config, internal/hub, internal/server, and internal/cli"
tags: [policy, provenance, trust, store, reindex, history]
---

# Ticket and comment trust changes live in append-only Markdown sidecars

**Status:** 2026-12-21. Design settled against `8920db9`; zero open questions. Not built.

> **In short.** Every trust change on a ticket or comment writes one immutable Markdown sidecar under `<ticket-dir>/trust-history/<YYYYMMDDTHHMMSSZ>-<ULID>.md` before updating the existing `trust:` field on `ticket.md` or the comment file. `provenance` and `source_ref` stay immutable, authorization defaults to host human approval (`trust:change`) with opt-in `trust_changer: true` tokens in host `config.yaml` and a hub-internal hook for named rules, SQLite indexes the sidecars into an ephemeral `trust_history` table rebuilt by `flapboard reindex`, and older binaries never erase or alter the history files on rollback.

**Why it matters.** Today Flapboard carries `trust` on tickets and comments, but has no mutation path and no canonical history recording who changed trust, from what level to what level, from what source, why, or when (Roadmap #6 in [`roadmap.md`](../roadmap.md), unshipped follow-up in [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md#3-data-provenance-trust-and-sensitivity-layer)). A current `trust` value alone is not evidence of a prior human, authorized-agent, or rule decision, and ephemeral SQLite events are wiped on `flapboard reindex`.

**The shape.** One pure validation and policy layer (`model.TrustChange`, `policy.ActionTrustChange`), one canonical store writer (`MarkdownStore`), one ephemeral SQLite projection (`trust_history`, schema v26) rebuilt from canonical Markdown on `flapboard reindex`, three additive `/v1/tickets/{id}/...` routes, and `flapboard trust set|history`.

**Cost.** One new sidecar subdirectory (`trust-history/`) created lazily only on tickets whose trust changes, one new ephemeral SQLite table (schema `25` → `26`), one new policy action (`trust:change`), one additive `config.yaml` token flag (`trust_changer`), two new SSE event types (`ticket.trust_changed`, `comment.trust_changed`), three new HTTP routes, and one new CLI command group (`flapboard trust`). No new frontmatter keys are added to `ticket.md` or `comments/*.md`.

**Start at [§2](#2-canonical-carrier-and-record-schema)** — the sidecar layout and record contract. Authorization, indexing, events, and compatibility follow from it.

**Needs your ruling:** None. The 2026-12-14 revised direction recorded in [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md#3-data-provenance-trust-and-sensitivity-layer) and the filed operator request specify *what* trust-change history must persist without selecting a carrier or authorization mechanism, and [D-PE8](../reference/policy-and-external-lifecycle.md#7-decision-ledger) is a designer decision (owner may overturn) establishing the `defect-verification.md` sidecar precedent. Guided by Flapboard's canonical/ephemeral and skew-safety invariants in [`AGENTS.md`](../../AGENTS.md) and [`operating-principles.md`](../operating-principles.md), this document settles the carrier, schema, authorization, index, event, HTTP, and CLI contract; every row in the [Decision Ledger](#9-decision-ledger) is a designer decision that the owner may overturn.

**Reads with:** [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md) (provenance, trust tiers, host-only human auth, and [D-PE8](../reference/policy-and-external-lifecycle.md#7-decision-ledger) sidecar precedent), [`policy-action-defaults.md`](../reference/policy-action-defaults.md) (external action defaults), and [`policy-bindings.md`](../reference/policy-bindings.md) (per-project `(project, role)` bindings).

---

## 1. What exists today

Verified against trunk at `8920db9`:

- **Canonical trust fields already exist.** `model.Ticket` and `model.Comment` ([`internal/model/model.go`](../../internal/model/model.go)) already persist `provenance`, `trust`, `sensitivity`, `source_ref`, and `lifecycle_state` in YAML frontmatter, with trust constants `TrustTrusted` (`"trusted"`), `TrustPeer` (`"peer"`), and `TrustUntrusted` (`"untrusted"`). `Ticket.EffectiveTrust()` and `Comment.EffectiveTrust()` return explicit `Trust`, then `DefaultTrustForProvenance(Provenance)`, then reporter/author fallbacks — and can return `""` when none of those match.
- **No post-creation trust mutation exists.** Normal `CreateTicket` and `AddComment` leave `Trust` empty; external intake (`UpsertExternalTicket`, `ImportExternalComment`, `ApplyBridgePayload`) initializes `Trust` on creation only. `UpdateTicket`, `UpdateComment`, `AdmitTicket`, `PromoteQuarantinedTrustedTickets`, and `RecordDefectVerification` never mutate `Trust`.
- **Rewriting `ticket.md` or `comments/*.md` drops unknown fields on rollback.** `MarkdownStore.UpdateTicket`, `UpdateComment`, and `MoveTicketIf` ([`internal/store/store.go`](../../internal/store/store.go)) decode and re-encode `ticket.md` and `comments/*.md` through typed structs. For that reason, [D-PE8](../reference/policy-and-external-lifecycle.md#7-decision-ledger) stores `defect-verification.md` as a sidecar inside the ticket directory, where older binaries never read or rewrite it and `os.Rename` preserves it across moves and slug renames.
- **SQLite is strictly ephemeral and `events` are wiped on reindex.** `Hub.Reindex` calls `MarkdownStore.LoadAll()` and `Index.Rebuild(projects, bundles)` ([`internal/hub/hub.go`](../../internal/hub/hub.go), [`internal/index/index.go`](../../internal/index/index.go)). `Index.Rebuild` deletes and does not replay the `events` table. `initSchema` checks `schema_version` (`25` today); whenever the stored version differs from the binary's target version, it drops and recreates the ephemeral tables cleanly so `Reindex` repopulates them from canonical Markdown.
- **Host-only human auth and operator-declared token capabilities are established.** `hasAdminHumanSession` plus `checkSameOriginCSRF` ([`internal/server/human_auth.go`](../../internal/server/human_auth.go)) authenticate host humans (`HumanPrincipal()`, `ID: "human:cookie"`, `IsHuman: true`). `TokenEntry.DefectVerifier` ([`internal/config/config.go`](../../internal/config/config.go)) establishes the pattern for host-only, opt-in token capabilities in `config.yaml` that older binaries ignore and preserve across `yaml.Node` edits.

---

## 2. Canonical carrier and record schema

### 2.1 Sidecar directory and filename

Trust-change history for a ticket and all of its comments lives in an append-only subdirectory inside the ticket's canonical directory ([D-TH1](#9-decision-ledger)):

```text
<store>/<project>/<ID>-<slug>/trust-history/<YYYYMMDDTHHMMSSZ>-<ULID>.md
```

- **Why a sidecar directory, not `ticket.md` or comment frontmatter:** Older binaries decode and re-encode `ticket.md` and `comments/*.md` through typed structs on every update and move, so any new frontmatter list on those files would be silently erased during a rollback. Older binaries never read, modify, or delete `trust-history/`, and both `MoveTicketIf` and slug renames move the entire `<ticket-dir>` atomically with `os.Rename`, preserving `trust-history/` untouched.
- **Why one immutable Markdown file per change, not a single growing file:** Each trust change writes one new file once via `writeFileAtomic` (refusing to overwrite an existing file), matching the immutable-record pattern of `comments/<YYYYMMDDTHHMMSSZ>-<cN>-<ULID>.md` and `responses/<ULID>.yaml` in [`internal/store/store.go`](../../internal/store/store.go). Prior audit records are never rewritten, truncated, or exposed to partial-rewrite corruption.
- **Lazy creation:** `trust-history/` is created (`0755`) only when the first trust change on that ticket or one of its comments is recorded. Tickets with no trust changes have no `trust-history/` directory.
- **Ticket moves and comment IDs:** History files are **never rewritten** on `flapboard move`. `ticket_id` inside each file preserves the ticket's canonical ID at the time of the change (linked to the current ID via `ticket.aliases`), while the enclosing ticket directory binds the record to the ticket's current canonical ID. Comment IDs (`c1`, `c2`, …) are invariant across moves and timestamp edits.

### 2.2 Markdown frontmatter format

Each file is a Markdown document with YAML frontmatter and an empty Markdown body (the same sidecar convention as `defect-verification.md` in [D-PE8](../reference/policy-and-external-lifecycle.md#7-decision-ledger)), parsed via `splitFrontmatter` and `yaml.Unmarshal` ([D-TH2](#9-decision-ledger)):

```markdown
---
id: 01JXYZ8K4M2N6P8Q0R2S4T6V8W
ticket_id: FLAPBOARD-42
target_kind: comment
comment_id: c3
old_trust: untrusted
new_trust: peer
source_ref: mschulkind-oss/flapboard#42
provenance: github:comment
actor_kind: human
actor: human:cookie
reason: maintainer confirmed reporter account on upstream thread
changed_at: 2026-12-21T14:05:12.123456789Z
---
```

Go model `model.TrustChange` in [`internal/model/model.go`](../../internal/model/model.go):

| Field | YAML / JSON tag | Rules |
| :--- | :--- | :--- |
| `ID` | `id` | Required ULID; must match the filename's `<ULID>` suffix on read. |
| `TicketID` | `ticket_id` | Required canonical ticket ID at the time of the change (`model.ParseTicketID`). Immutable across moves. |
| `TargetKind` | `target_kind` | Required: `"ticket"` (`TrustTargetTicket`) or `"comment"` (`TrustTargetComment`). |
| `CommentID` | `comment_id,omitempty` | Empty when `target_kind == "ticket"`; normalized `cN` (`model.NormalizeCommentID`) when `target_kind == "comment"`. |
| `OldTrust` | `old_trust` (no `omitempty`) | Item's `EffectiveTrust()` immediately before the change: `"trusted"`, `"peer"`, `"untrusted"`, or `""` when prior trust was unset. Never fabricated as `"untrusted"` when unset (`truthful-observable-state`). |
| `NewTrust` | `new_trust` | Required: `"trusted"`, `"peer"`, or `"untrusted"`. Must strictly differ from `OldTrust` (no-op changes are refused). |
| `SourceRef` | `source_ref,omitempty` | Canonical source reference derived by the hub from item metadata ([§3.1](#31-pure-decisions)), never taken from the caller. |
| `Provenance` | `provenance,omitempty` | Snapshot of the item's immutable `provenance` at the time of the change. |
| `ActorKind` | `actor_kind` | Required: `"human"` (`TrustActorHuman`), `"agent"` (`TrustActorAgent`), or `"rule"` (`TrustActorRule`). |
| `Actor` | `actor` | Required authoritative principal or rule identity (e.g. `human:cookie`, `participant:triage`, `rule:dependabot-trusted`). Never derived from `X-Actor` or the request body. |
| `RuleID` | `rule_id,omitempty` | Required non-empty rule identifier when `actor_kind == "rule"` (and `actor` must equal `"rule:" + rule_id`); must be empty otherwise. |
| `Reason` | `reason` | Required non-empty trimmed string; capped at `model.MaxBodyBytes` (`256 KiB`, `256 * 1024` bytes). |
| `ChangedAt` | `changed_at` | Required non-zero UTC timestamp (`time.Time`, RFC3339Nano). |

---

## 3. Pure decisions, one writer, and write ordering

### 3.1 Pure decisions

Keep validation, derivation, and authorization pure and unit-testable with zero I/O:

1. **Trust normalization (`internal/model`):** `NormalizeTrust(s string) (string, error)` accepts `"trusted"`, `"peer"`, or `"untrusted"` (case-insensitive, trimmed) and fails closed on empty or unknown values.
2. **Record validation (`internal/model`):** `ValidateTrustChange(rec TrustChange) error` checks every table invariant in [§2.2](#22-markdown-frontmatter-format), including `NewTrust != OldTrust`, `TargetKind`/`CommentID` consistency, `ActorKind`/`RuleID`/`Actor` consistency, trimmed non-empty `Reason <= model.MaxBodyBytes`, and non-zero `ChangedAt`.
3. **Canonical source-reference derivation (`internal/store` or `internal/model`):** Pure `DeriveTrustSourceRef(t Ticket, c *Comment) string`:
   - For a comment target (`c != nil`): first non-empty of `c.SourceRef`, `c.ExternalURL`, `t.SourceRef`, formatted `t.ExternalRef` (`<adapter>:<key>` when both are set, or `<key>` if `adapter` is empty), else `""`.
   - For a ticket target (`c == nil`): first non-empty of `t.SourceRef`, formatted `t.ExternalRef`, else `""`.
4. **Authorization (`internal/policy`):** `Engine.Evaluate` for `ActionTrustChange` ([§4](#4-authorization-and-attribution)).

### 3.2 One writer and atomic write ordering

`MarkdownStore` ([`internal/store/store.go`](../../internal/store/store.go)) is the **sole writer** of `trust-history/*.md` and of post-creation `trust:` updates on `ticket.md` and `comments/*.md`. All trust mutations serialize under `MarkdownStore.mu` ([D-TH3](#9-decision-ledger)).

Store API:

- `(*MarkdownStore).ChangeTicketTrust(id string, req model.TrustChange) (model.Ticket, model.TrustChange, error)`
- `(*MarkdownStore).ChangeCommentTrust(ticketID, commentID string, req model.TrustChange) (model.Ticket, model.Comment, model.TrustChange, error)`
- `(*MarkdownStore).ListTrustHistory(id string) ([]model.TrustChange, error)`

Exact write sequence under `s.mu`:

1. Locate `<ticket-dir>` via `findTicketDirLocked`, read canonical `ticket.md` (and target `comments/<file>.md` for `ChangeCommentTrust`, returning `store.ErrNotFound` if the comment does not exist).
2. Populate immutable canonical fields on `rec`: `ID` (fresh ULID), `TicketID: t.ID`, `TargetKind`, `CommentID` (normalized `cN` for comment), `OldTrust: item.EffectiveTrust()`, `SourceRef: DeriveTrustSourceRef(...)`, `Provenance: item.Provenance`, `Reason: strings.TrimSpace(req.Reason)`, `ChangedAt` (UTC `time.Now()` when zero).
3. If `rec.NewTrust == rec.OldTrust`, return `store.ErrTrustUnchanged` without creating `trust-history/` or writing any file. Run `model.ValidateTrustChange(rec)`.
4. Write `<ticket-dir>/trust-history/<YYYYMMDDTHHMMSSZ>-<ULID>.md` once via `writeFileAtomic(..., 0o644)` (refusing overwrite if the path already exists).
5. Mutate **only** `t.Trust = rec.NewTrust` and `t.UpdatedAt = rec.ChangedAt.Truncate(time.Second)` on `ticket.md` (or **only** `c.Trust = rec.NewTrust` on the comment `.md` file, leaving `ticket.md` untouched so a comment trust change touches only two files). Never modify `Provenance`, `SourceRef`, `Sensitivity`, or `LifecycleState`. Run `markdownWriteFault` and `writeFileAtomic` on the target Markdown file.
6. **Synchronous failure rollback:** If step 5 returns an error (including `markdownWriteFault` in tests), remove the just-written `trust-history` file before releasing `s.mu` and return the error. Neither SQLite nor the pub/sub bus is updated.
7. **Rename ordering and durability boundary:** Writing and renaming the history file before rewriting `ticket.md` or the comment file orders the two atomic renames so a process crash or synchronous write failure never leaves an updated `trust:` field on `ticket.md` or a comment file without its history file already renamed into place. Note that `writeFileAtomic` ([`internal/store/store.go`](../../internal/store/store.go)) calls `Sync()` on the temporary file before `os.Rename` but does not fsync `trust-history/` or `<ticket-dir>` after directory creation or rename; this design keeps the same store durability boundary used by `ticket.md`, `comments/*.md`, and `defect-verification.md` rather than claiming sudden-power-loss directory-fsync guarantees that `writeFileAtomic` does not establish.

### 3.3 Reading and ordering

`readTrustHistory(ticketDir string) ([]model.TrustChange, error)`:

- Returns `nil, nil` when `trust-history/` does not exist.
- Skips subdirectories and non-`.md` files (including leftover `.tmp-*` temp files), matching `comments/` scanning in `readTicketDir`.
- Parses each `.md` file with `splitFrontmatter` + `yaml.Unmarshal`, confirms the filename ULID matches `rec.ID`, and runs `model.ValidateTrustChange(rec)`. Any malformed or invalid `.md` file fails closed with an error naming the file — never silently skipped.
- Sorts entries deterministically by `ChangedAt ASC`, tie-broken by `ID ASC`.

### 3.4 Forbidden behavior

- **Provenance is immutable:** Trust changes must never alter `provenance` or `source_ref` on tickets or comments.
- **No silent promotion:** Reading, considering, replying, editing, resolving, admitting (`AdmitTicket`, `PromoteQuarantinedTrustedTickets`), GitHub refresh (`refreshExternalTicket`), bridge apply, and defect verification (`RecordDefectVerification`) must never change `trust` or write `trust-history/` records.
- **No inferred publication authority:** Changing `trust` never authorizes or triggers `gate:publish`, `gate:reply`, `gate:close_external`, or `gate:pr_*` actions, and never retroactively executes queued work.

---

## 4. Authorization and attribution

### 4.1 Policy action and host-only token opt-in

Add canonical policy action `policy.ActionTrustChange = "trust:change"` (`NormalizeAction` aliases `"trust_change"` and `"change_trust"`) in [`internal/policy/policy.go`](../../internal/policy/policy.go) ([D-TH4](#9-decision-ledger)).

Add one optional boolean field on host-only `config.yaml` `tokens:` entries (`config.TokenEntry.TrustChanger`, `yaml:"trust_changer,omitempty" json:"trust_changer,omitempty"`, default `false`), propagated through `config.ResolvedToken.TrustChanger` to `policy.Principal.TrustChanger` ([`internal/config/config.go`](../../internal/config/config.go), [`internal/policy/policy.go`](../../internal/policy/policy.go)).

Why `trust_changer: true` on `tokens:` rather than a `PolicyRule` allow: in `Engine.Evaluate`, a built-in `EffectRequireHuman` outranks an explicit `EffectAllow` rule (the exact reason [D-PE8](../reference/policy-and-external-lifecycle.md#7-decision-ledger) uses `defect_verifier: true` and `external_defaults`). An explicit `PolicyRule` with `deny` or `require_human` still outranks `trust_changer: true`, so operators can tighten any authorized agent by project, kind, provenance, or trust.

### 4.2 Evaluation order for `trust:change`

In `Engine.Evaluate` for `ActionTrustChange`:

1. **Refused principal kinds:** `poller`, `bridge`, `anonymous`, and `consumer` principals receive `EffectDeny` (`default:trust-change-denied-principal`).
2. **Explicit rules:** Hub `config.yaml` and target `project.yaml` `PolicyRule` entries apply with standard precedence (`deny > require_human > allow`).
3. **Built-in rule:**
   - **Host-admin human (`p.IsHuman == true`):** built-in `EffectRequireHuman` (`default:trust-change`, `Origin: "default"`), which `p.IsHuman == true` satisfies (`Allowed: true`).
   - **Authorized agent (`p.TrustChanger == true`):**
     - If `len(p.Bindings) > 0`: allowed (`EffectAllow`, `token:trust-changer`, `Origin: "config.yaml"`) **only** when the principal also holds an active `(res.Project, maintainer)` binding for the target ticket's project. A `viewer` or `reporter` binding on project B never gains `trust:change` on project B (preserving per-project role isolation in [`policy-bindings.md`](../reference/policy-bindings.md)).
     - If legacy scoped or unscoped token (`len(p.Bindings) == 0`): allowed (`EffectAllow`, `token:trust-changer`, `Origin: "config.yaml"`), subject to existing `checkTicketInScope` / `ScopeProject` isolation (`404` out of scope).
   - **Any other token (`p.TrustChanger == false`):** `EffectRequireHuman` (`default:trust-change`, `Origin: "default"`), yielding `Allowed: false` (`403 human_approval_required`). None of `viewer`, `reporter`, or `maintainer` implicitly grants `trust:change`.

`flapboard policy explain --action trust:change --ticket <id>` and `flapboard policy rules` expose `trust:change` automatically through `Engine.Evaluate` and `RulesForPrincipal`.

### 4.3 Authoritative attribution across all three writer types

The hub sets `ActorKind`, `Actor`, and `RuleID` strictly from authoritative server state — never from `X-Actor` or HTTP request JSON ([D-TH5](#9-decision-ledger)):

| Writer | Entry point | `actor_kind` | `actor` | `rule_id` |
| :--- | :--- | :--- | :--- | :--- |
| **Person** | HTTP with valid host-admin `flapboard_human_session` cookie + same-origin CSRF (`p.IsHuman == true`) | `"human"` | `p.ID` (`"human:cookie"`) | `""` |
| **Authorized agent** | HTTP / CLI with bearer token carrying `trust_changer: true` passing `ActionTrustChange` | `"agent"` | `p.ID` (e.g. `participant:<name>`, `project:<slug>`, `jail:<jail>`, `proxy:<token>:<caller>`, `hub`) | `""` |
| **Named automatic rule** | Hub-internal `Hub.ApplyTicketTrustRule` / `Hub.ApplyCommentTrustRule` (not reachable from HTTP/CLI request bodies) | `"rule"` | `"rule:" + ruleID` | `ruleID` |

**Scope boundary on automatic rules:** This design ships the canonical schema, store, index, reindex, event, and hub-internal rule-recording seam (`actor_kind: "rule"`, `rule_id`) so any named rule records attributable history identically to humans and authorized agents. It does **not** add a new declarative `config.yaml` / `project.yaml` auto-trust rule language or change `trusted_authors` (which continues to govern Gate 1 admission only and never mutates `Trust`). Automatic bot-trust policy rules remain a separate future follow-up; a rule for a known dependency bot will target only its matched item/comment when added, never extending implicitly to other commenters ([D-TH5](#9-decision-ledger)).

---

## 5. Ephemeral SQLite index and `flapboard reindex`

`flapboard.db` stays strictly ephemeral and rebuildable ([D-TH6](#9-decision-ledger)):

1. **Canonical scan (`MarkdownStore.LoadAll`):** Extend `store.TicketBundle` with `TrustHistory []model.TrustChange`. `LoadAll` calls `readTrustHistory(tDir)` for every ticket directory and fails closed if any history file is malformed.
2. **Schema v26 (`internal/index/index.go`):** Bump `schema_version` from `25` to `26` and add table `trust_history`:

   ```sql
   CREATE TABLE IF NOT EXISTS trust_history (
       id                 TEXT PRIMARY KEY,
       ticket_id          TEXT NOT NULL,
       recorded_ticket_id TEXT NOT NULL,
       target_kind        TEXT NOT NULL,
       comment_id         TEXT NOT NULL DEFAULT '',
       old_trust          TEXT NOT NULL,
       new_trust          TEXT NOT NULL,
       source_ref         TEXT NOT NULL DEFAULT '',
       provenance         TEXT NOT NULL DEFAULT '',
       actor_kind         TEXT NOT NULL,
       actor              TEXT NOT NULL,
       rule_id            TEXT NOT NULL DEFAULT '',
       reason             TEXT NOT NULL,
       changed_at         TEXT NOT NULL
   );
   CREATE INDEX IF NOT EXISTS idx_trust_history_ticket ON trust_history(ticket_id, changed_at, id);
   ```

   `ticket_id` stores the ticket's **current** canonical ID for fast lookup; `recorded_ticket_id` preserves the immutable `ticket_id` written inside the Markdown file. Like `comments`, `ticket_aliases`, and `ticket_lifecycle_subscriptions` in [`internal/index/index.go`](../../internal/index/index.go), `trust_history.ticket_id` intentionally uses a plain `TEXT NOT NULL` column with **no** `REFERENCES tickets(id) ON DELETE CASCADE` constraint: SQLite runs with `PRAGMA foreign_keys=ON`, and `moveTicketAndEvent` deletes the old `tickets` row (`DELETE FROM tickets WHERE id = ?`) before rekeying child rows and inserting the moved ticket, so an `ON DELETE CASCADE` foreign key would cascade-delete the ticket's history during a move.
3. **Live updates:**
   - Ticket trust change: single SQLite transaction updates `tickets.trust` and `tickets.updated_at`, inserts the `trust_history` row, and appends the `ticket.trust_changed` event (`UpsertTicketTrustAndEvent`).
   - Comment trust change: single SQLite transaction updates `comments.trust`, inserts the `trust_history` row, and appends the `comment.trust_changed` event (`UpdateCommentTrustAndEvent`).
   - Ticket move (`moveTicketAndEvent` inside `MoveTicketAndEvent`): executes `UPDATE trust_history SET ticket_id = ? WHERE ticket_id = ?` (rekeying `oldID` → `moved.ID` while leaving `recorded_ticket_id` unchanged) in the same transaction alongside `UPDATE ticket_lifecycle_subscriptions SET ticket_id = ? WHERE ticket_id = ?`, so live reads after `flapboard move` match post-reindex reads identically.
4. **Reindex (`Index.Rebuild`):** Clears `trust_history` alongside all other ephemeral tables and repopulates every row from `bundle.TrustHistory` (using `bundle.Ticket.ID` as `ticket_id` and `rec.TicketID` as `recorded_ticket_id`). Deleting `flapboard.db` and running `flapboard reindex` restores every ticket trust level, comment trust level, and trust-change history record identically.
5. **Read path:** `Hub.ListTrustHistory(ticketID, commentID)` reads from `Index.ListTrustHistory` (resolving aliases via `tickets`/`ticket_aliases` just like `GetTicket`, returning entries ordered by `changed_at ASC, id ASC`, and preserving `rec.TicketID = recorded_ticket_id`).

---

## 6. Subscriber notifications without exposing restricted content

Each committed trust change publishes one event through the existing ticket event pipeline (`internal/index` → `Hub.publish` → `Server.handleEvents`) ([D-TH7](#9-decision-ledger)):

- **Event types:** `ticket.trust_changed` (ticket target) and `comment.trust_changed` (comment target, with `CommentID: c.ID`).
- **Envelope metadata:** `Project`, `TicketID` (current canonical ID), `DisplayID`, `Status`, `Kind`, `Actor` (`rec.Actor`), `Watchers` (`t.Watchers`), `Provenance` (immutable item provenance), `Trust` (`rec.NewTrust`), `Sensitivity` (item's effective sensitivity), `SourceRef` (`rec.SourceRef`), `LifecycleState` (item's lifecycle state).
- **Minimal, non-leaking `Payload`:** Carries only `history_id`, `target_kind`, `comment_id` (when comment), `old_trust`, `new_trust`, `actor_kind`, `actor`, `rule_id` (when non-empty), `source_ref` (when non-empty), and `changed_at`. **Never includes** `ticket.Body`, `comment.Body`, or free-text `reason` (matching `emitDefectVerificationEvent` in [`internal/hub/external.go`](../../internal/hub/external.go)), so broadcast watch logs never leak restricted context. Eligible subscribers fetch `reason` on demand via `GET /v1/tickets/{id}/trust-history`.
- **Eligibility and isolation:** `Server.eventReadable` ([`internal/server/policy_api.go`](../../internal/server/policy_api.go)) already gates every ticket/comment event on `ActionTicketRead` (compartment boundary, visibility, trusted `X-Scope-Project` isolation, and fail-closed read checks). Quarantined items remain suppressed from `watch --for` duty streams by `EventFilter.Matches`.

---

## 7. HTTP API and CLI surface

### 7.1 Additive HTTP routes

All three routes use `s.requireAuthOrHumanSession` ([`internal/server/policy_api.go`](../../internal/server/policy_api.go)). When a write route is authenticated by human session cookie (no bearer token), it enforces `hasAdminHumanSession` + `checkSameOriginCSRF` and refreshes the rolling cookie via `setHumanSessionCookie` (identical to human-gated routes; named consumer cookies are rejected with `403 human_approval_required`). Under `--read-only`, both `POST` routes return `403 read_only`; `GET` remains allowed ([D-TH8](#9-decision-ledger)).

1. **`POST /v1/tickets/{id}/trust`**
   - Body (capped via `http.MaxBytesReader` at `6*model.MaxBodyBytes + 4*1024`): `{"trust": "trusted|peer|untrusted", "reason": "<non-empty text>"}`.
   - Checks in order: JSON decode → `checkTicketInScope` + `ScopeProject` (`404` out of scope) → `ActionTrustChange` policy evaluation (`403 human_approval_required` with hint naming `flapboard auth browser` and `trust_changer: true`, or `403 policy_denied`) → hub/store write.
   - `200 OK`: `{"ticket": <ticketResponse>, "trust_change": <model.TrustChange>}`.
   - `400`: `invalid_json`, `invalid_trust`, `invalid_reason`, `trust_unchanged`.
   - `404`: `not_found`.
2. **`POST /v1/tickets/{id}/comments/{cid}/trust`**
   - Same request body, auth, CSRF, scope, and `ActionTrustChange` checks; normalizes `cid` (`400 invalid_comment_id` on malformed `cid`; `404 not_found` when ticket or comment is missing or out of scope).
   - `200 OK`: `{"comment": <redacted model.Comment>, "trust_change": <model.TrustChange>}`.
3. **`GET /v1/tickets/{id}/trust-history`**
   - Optional query param `?comment=<cid>` (validates via `model.NormalizeCommentID`; returns `400 invalid_comment_id` if malformed).
   - Applies the exact same `checkTicketInScope` and `ActionTicketRead` read gate as `GET /v1/tickets/{id}` (returns `404 not_found` when missing, out of scope, or denied by compartment/visibility policy).
   - `200 OK`: `{"ticket_id": "<current canonical ID>", "entries": [<model.TrustChange>, ...]}` (`entries` is always `[]`, never `null`, when empty).

Existing `GET /v1/tickets/{id}`, `PATCH /v1/tickets/{id}`, `PATCH /v1/tickets/{id}/comments/{cid}`, and `/v1/ui/*` response shapes remain unchanged.

### 7.2 CLI surface

Add top-level `flapboard trust` subcommand group (registered in root help and Goldfish CLI discovery manifest) ([D-TH8](#9-decision-ledger)):

- `flapboard trust set <ticket> [--comment <cid>] --trust <trusted|peer|untrusted> --reason <text> [--json]`
  - Calls `POST /v1/tickets/{id}/trust` (or `POST /v1/tickets/{id}/comments/{cid}/trust` when `--comment` is set).
  - Requires `--trust` and `--reason` (fail fast client-side with actionable usage error on missing or invalid values).
- `flapboard trust history <ticket> [--comment <cid>] [--json]`
  - Calls `GET /v1/tickets/{id}/trust-history` (with `?comment=<cid>` when given).
  - Text output prints a clean chronological table/list (`changed_at`, target, `old_trust -> new_trust`, `actor`, `source_ref`, `reason`) or a clear empty-state message when no trust changes exist.
- **Older-hub skew error:** When any `flapboard trust` call hits an older hub returning a bare `404` (non-JSON route miss), map it through `dedicatedRouteSkewError` (`"hub does not support trust-change history; nothing was written; upgrade the hub daemon"`) with zero silent fallback.

---

## 8. Version skew, rollback, and what done looks like

### 8.1 Version skew and rollback safety

- **New CLI → old hub:** Dedicated `/v1/tickets/{id}/trust`, `/v1/tickets/{id}/comments/{cid}/trust`, and `/v1/tickets/{id}/trust-history` routes return bare `404` on an old hub; `dedicatedRouteSkewError` fails loudly and writes nothing. All existing CLI commands work unchanged.
- **Old CLI → new hub:** All existing routes, request bodies, and response JSON shapes are unchanged. `ticket.Trust` and `comment.Trust` are existing fields already understood by older clients.
- **Hub rollback (new → old on the same canonical store):**
  - `ticket.md` and `comments/*.md` carry no new frontmatter keys; only the existing `trust:` key changes.
  - `trust-history/*.md` lives in a dedicated sidecar subdirectory that older hubs never read, overwrite, or delete, and that survives `MoveTicket` and slug renames via whole-directory `os.Rename`.
  - `tokens[].trust_changer` in `config.yaml` is ignored by older hubs (granting nothing) and preserved across `yaml.Node` edits.
  - Ephemeral SQLite schema `26` resets automatically on an older v25 hub (`initSchema` recreates when `schema_version != 25`) without touching `trust-history/*.md`. Re-upgrading and running `flapboard reindex` restores the full `trust_history` table with zero data loss.

### 8.2 What done looks like

1. **Ticket and comment trust changes persist canonically.** Calling `POST /v1/tickets/{id}/trust` and `POST /v1/tickets/{id}/comments/{cid}/trust` (and `flapboard trust set`) writes immutable `<ticket-dir>/trust-history/<YYYYMMDDTHHMMSSZ>-<ULID>.md` files containing `id`, `ticket_id`, `target_kind`, `comment_id` (for comments), `old_trust`, `new_trust`, `source_ref`, `provenance`, `actor_kind`, `actor`, `rule_id` (for rules), `reason`, and `changed_at`, updates `trust:` on the target Markdown file, and leaves `provenance` and `source_ref` untouched.
2. **Reindex round-trip preserves all history without data loss.** After recording ticket-level and comment-level trust changes (including multiple sequential changes on the same item, an initially unset `old_trust: ""`, a hub-internal rule change `actor_kind: "rule"`, and a cross-project `flapboard move`), deleting `flapboard.db` and running `flapboard reindex` produces byte-equivalent trust levels and identical `GET /v1/tickets/{id}/trust-history` / `flapboard trust history` results.
3. **Authorization, anti-spoofing, and compartment isolation hold.** Host-admin cookies (`actor_kind: "human"`) and `trust_changer: true` tokens (`actor_kind: "agent"`, additionally requiring `maintainer` on the project when `bindings:` is configured) succeed; ordinary tokens receive `403 human_approval_required`; `poller`/`bridge`/`anonymous`/`consumer` receive `403`; explicit `PolicyRule` `deny`/`require_human` overrides `trust_changer: true`; `X-Actor` and caller-supplied `source_ref` or `actor_kind` are ignored; out-of-scope or cross-compartment callers receive `404` on reads/writes and never receive `ticket.trust_changed` or `comment.trust_changed` SSE events; SSE payloads omit `reason` and bodies.
4. **Failure and skew safety hold.** A simulated Markdown write failure (`markdownWriteFault`) removes the pending history file and leaves disk and SQLite unchanged; a malformed `.md` file in `trust-history/` fails closed on read and `flapboard reindex`; ordinary `UpdateTicket`/`UpdateComment`/`MoveTicket` never disturb `trust-history/`; `flapboard trust` against an older hub fails cleanly via `dedicatedRouteSkewError` without silent fallback.

---

## 9. Decision Ledger

Every row below is a designer decision that the owner may overturn, addressing the unshipped trust-history requirement in [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md#3-data-provenance-trust-and-sensitivity-layer) and Roadmap #6 in [`roadmap.md`](../roadmap.md) (plus the filed operator request).

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D-TH1 | Designer decision, owner may overturn: store both ticket-level and comment-level trust-change history as append-only, immutable Markdown files under `<ticket-dir>/trust-history/<YYYYMMDDTHHMMSSZ>-<ULID>.md` (created lazily; never rewritten on `flapboard move`). Rejected: `ticket.md` or `comments/*.md` frontmatter lists (erased by older binaries on rewrite), single mutable `trust-history.md` file (rewrites prior audit history on every append), and SQLite-only storage (wiped by `flapboard reindex`). | 2026-12-21 | [§2.1](#21-sidecar-directory-and-filename) | No |
| D-TH2 | Designer decision, owner may overturn: format each `trust-history/*.md` file as YAML frontmatter with an empty Markdown body (matching `defect-verification.md`), carrying `id`, `ticket_id`, `target_kind`, `comment_id`, `old_trust` (without `omitempty`, preserving `""` when unset), `new_trust` (strictly different from `old_trust`), canonical `source_ref`, `provenance` snapshot, `actor_kind`, `actor`, `rule_id`, trimmed `reason` (capped at `model.MaxBodyBytes`, `256 KiB`), and UTC `changed_at`. Malformed files fail closed. | 2026-12-21 | [§2.2](#22-markdown-frontmatter-format) | No |
| D-TH3 | Designer decision, owner may overturn: serialize trust changes under `MarkdownStore.mu`, write and rename `trust-history/<ts>-<ULID>.md` first via `writeFileAtomic`, then update only `trust:` on `ticket.md` (plus `updated_at`) or the comment file (leaving `ticket.md` untouched for 2-file atomicity), removing the pending history file on synchronous write error and keeping the existing `writeFileAtomic` durability boundary (temp-file fsync without directory fsync). Provenance and `source_ref` stay immutable; reading, replying, admitting, and defect verification never mutate trust. | 2026-12-21 | [§3.2](#32-one-writer-and-atomic-write-ordering) | No |
| D-TH4 | Designer decision, owner may overturn: add canonical policy action `trust:change` (`ActionTrustChange`) defaulting to `EffectRequireHuman`, plus host-only opt-in `tokens[].trust_changer: true` in `config.yaml` (requiring `maintainer` on the target project when `bindings:` is set, still overridable by explicit `deny`/`require_human` `PolicyRule`s, and denying `poller`/`bridge`/`anonymous`/`consumer`). Rejected: granting `trust:change` to all `maintainer` tokens by default, or loosening a built-in `require_human` via `PolicyRule` allow (outranked by `Engine.Evaluate` precedence). | 2026-12-21 | [§4.1](#41-policy-action-and-host-only-token-opt-in) | No |
| D-TH5 | Designer decision, owner may overturn: derive `actor_kind` and `actor` strictly from authoritative server state (`human:cookie` for host-admin cookie, `principal.ID` for `trust_changer: true` tokens, `rule:<rule_id>` only via hub-internal rule methods — never from `X-Actor` or HTTP request JSON). Ship the `actor_kind: "rule"` schema and hub seam now, deferring declarative auto-trust bot-rule config syntax to a separate follow-up so `trusted_authors` stays Gate-1-only. | 2026-12-21 | [§4.3](#43-authoritative-attribution-across-all-three-writer-types) | No |
| D-TH6 | Designer decision, owner may overturn: extend `store.TicketBundle` with `TrustHistory`, bump ephemeral SQLite schema `25` → `26` with a `trust_history` table (`ticket_id TEXT NOT NULL` without `ON DELETE CASCADE`, matching `comments`/`ticket_lifecycle_subscriptions`, plus immutable `recorded_ticket_id`), rekey `ticket_id` in `moveTicketAndEvent`, and rebuild `trust_history` cleanly from canonical `trust-history/*.md` during `flapboard reindex`. | 2026-12-21 | [§5](#5-ephemeral-sqlite-index-and-flapboard-reindex) | No |
| D-TH7 | Designer decision, owner may overturn: emit `ticket.trust_changed` and `comment.trust_changed` events through the existing read/compartment-filtered event pipeline (`eventReadable`, `EventFilter.Matches`) with structured metadata only, omitting `reason` and item bodies so watch streams never leak restricted content. | 2026-12-21 | [§6](#6-subscriber-notifications-without-exposing-restricted-content) | No |
| D-TH8 | Designer decision, owner may overturn: expose additive routes `POST /v1/tickets/{id}/trust`, `POST /v1/tickets/{id}/comments/{cid}/trust`, and `GET /v1/tickets/{id}/trust-history` (with optional `?comment=<cid>`), plus `flapboard trust set|history` CLI commands using `dedicatedRouteSkewError` against older hubs, leaving all existing ticket/comment/UI routes unchanged. | 2026-12-21 | [§7](#7-http-api-and-cli-surface) | No |

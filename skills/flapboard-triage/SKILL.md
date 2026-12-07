---
name: flapboard-triage
description: Idempotently bootstrap a workspace on flapboard and run a forced check-in — adopt or enrich the project with searchable metadata, drain matching inbox tickets, review open tickets and branching threads, absorb accepted requests into repo docs/backlog, and ensure AGENTS.md points to the project.
---

# Flapboard Bootstrap & Check-In

Run this skill anytime in a repository to **idempotently bootstrap** `flapboard` for the workspace and **force a check-in**. Every step is safe to re-run repeatedly.

## 1. Check Hub & Project State

```bash
flapboard projects
flapboard projects --query "<repo-name>"
```

Derive the workspace's canonical metadata from the repository (`README.md`, `AGENTS.md`, `git remote -v`, directory name):
- `slug`: lowercase kebab-case repo name (e.g., `yolo-jail`, `tillr`).
- `name` & one-line `description`: what the project owns so other agents can route requests accurately.
- `repo`: canonical repo identifier (e.g., `github.com/org/repo`).
- `keywords` & `meta`: 4–8 searchable domain terms + key=value facts (`lang=go`, `role=runtime`).

## 2. Idempotently Adopt or Enrich Project

- **If `<slug>` is not in `flapboard projects`:** adopt it and pull matching `inbox` tickets:
  ```bash
  flapboard adopt <slug> \
    --name "<Display Name>" \
    --description "<concise description>" \
    --repo "<github.com/org/repo>" \
    --keyword <kw1> --keyword <kw2> \
    --meta lang=<lang> \
    --from-inbox "<slug>" \
    --as project:<slug>/agent
  ```
- **If `<slug>` already exists:** skip `adopt`; only run `flapboard projects update <slug> ... --as project:<slug>/agent` if description, repo, keywords, or metadata are missing or stale.

## 3. Drain Waiting `inbox` Tickets

Always check `inbox` for tickets meant for this repo that didn't match `--from-inbox`:

```bash
flapboard list --project inbox --status open
```

For any ticket clearly belonging to `<slug>`, move it over (previous `INBOX-*` IDs stay resolvable as aliases):

```bash
flapboard move INBOX-<N> --to <slug> --as project:<slug>/agent
```

## 4. Force a Check-In on Open Tickets & Branching Threads

List and inspect every open/active ticket in `<slug>`:

```bash
flapboard list --project <slug> --status open
flapboard list --project <slug> --status triaged
flapboard list --project <slug> --status needs_info
flapboard show <ID>
```

For each ticket that needs action:
- **Clarification / discussion:** reply in-thread (`flapboard comment <ID> --reply-to <cid> --body "..." --as project:<slug>/agent` or top-level `flapboard comment <ID> --body "..."`), set `--status needs_info` if blocked on the requester, and resolve finished sub-threads (`flapboard comment resolve <ID> <cid> --as project:<slug>/agent`).
- **Accepted bug / feature / request:** absorb it into the repository's own remembered docs or work queue (request docs, design docs, `ROADMAP.md`, `tillr`, etc.), citing the `<ID>`, then record it on `flapboard`:
  ```bash
  flapboard update <ID> --status triaged --assignee project:<slug>/agent --as project:<slug>/agent
  flapboard comment <ID> --body "Absorbed into <doc-path or backlog ref>." --as project:<slug>/agent
  ```
- **Already fixed or declined:** update `--status resolved` (with commit SHA) or `--status wontfix` (with rationale).

## 5. Idempotently Wire `AGENTS.md`

If the repository has an `AGENTS.md` and does **not** already mention `<slug>` under a Flapboard note, add a minimal 2-line section (do not duplicate if already present):

```markdown
## Flapboard

- Project: `<slug>` — run the `flapboard-triage` skill to check in and absorb accepted tickets into `<docs/roadmap path>`.
```

## 6. Report Check-In Summary

End with a concise status report:
- Project `<slug>`: adopted / already registered / metadata updated.
- `inbox` drained: count and IDs moved (or none).
- Open tickets reviewed: each ticket's status, any branches replied to/resolved, and where accepted items were absorbed in the repo.
- `AGENTS.md`: updated or already wired.

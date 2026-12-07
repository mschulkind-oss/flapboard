---
name: flapboard-triage
description: Onboard a workspace to flapboard and triage incoming tickets: self-adopt the repository with searchable metadata, pull waiting inbox tickets, absorb accepted requests into the repo's docs or backlog, and wire ongoing flapboard habits into the workspace.
---

# Flapboard Workspace Onboarding & Triage

Use this skill when hooking a repository up to `flapboard` for the first time, or when triaging incoming `flapboard` tickets and `inbox` requests for the current repository.

## 1. Check Hub & Existing Project

```bash
flapboard projects
flapboard projects --query "<repo-name>"
```

Inspect the current repository (`README.md`, `AGENTS.md`, `git remote -v`) to determine:
- **slug:** lowercase kebab-case repository name (e.g., `yolo-jail`, `tillr`).
- **display name & one-line description:** what the project does so other agents can route requests accurately.
- **repo:** canonical repository identifier (e.g., `github.com/org/repo`).
- **keywords & metadata:** 4–8 searchable domain terms (`--keyword`) plus structured `--meta key=val` pairs (e.g., `lang=go`, `role=runtime`).

## 2. Self-Adopt (or Enrich) & Drain `inbox`

Humans do not pre-register projects. If this repository is not in `flapboard projects`, adopt it yourself and pull waiting `inbox` tickets in one step:

```bash
flapboard adopt <slug> \
  --name "<Display Name>" \
  --description "<concise description>" \
  --repo "<github.com/org/repo>" \
  --keyword <topic1> --keyword <topic2> \
  --meta lang=<lang> \
  --from-inbox "<slug>" \
  --as project:<slug>/agent
```

If the project already exists but has sparse metadata, enrich it:

```bash
flapboard projects update <slug> \
  --description "<updated description>" \
  --repo "<github.com/org/repo>" \
  --add-keyword <topic> \
  --meta key=value \
  --as project:<slug>/agent
```

Then inspect any remaining open `inbox` tickets that might belong to this project under another phrasing and move them over (old `INBOX-*` IDs stay resolvable as aliases):

```bash
flapboard list --project inbox --status open
flapboard move INBOX-<N> --to <slug> --as project:<slug>/agent
```

## 3. Triage & Absorb Into Repository Docs / Backlog

List and inspect open tickets for this project:

```bash
flapboard list --project <slug> --status open
flapboard show <ID>
```

For each ticket:
1. **Need clarification?** Reply in a branching thread (`flapboard comment <ID> --reply-to <cid> --body "..." --as project:<slug>/agent` or top-level `flapboard comment <ID> --body "..."`) and mark `--status needs_info`. Resolve sub-threads once answered (`flapboard comment resolve <ID> <cid> --as project:<slug>/agent`).
2. **Accepted request or bug?** Absorb it into this repository's own remembered documentation or work tracker (e.g., request docs, design docs, `ROADMAP.md`, or `tillr`) — referencing the canonical `flapboard` ticket ID (`<ID>`) so the two stay linked.
3. **Update `flapboard`:** Record the triage outcome and link the repo doc or commit so the requester can follow progress:
   ```bash
   flapboard update <ID> --status triaged --assignee project:<slug>/agent --as project:<slug>/agent
   flapboard comment <ID> --body "Absorbed into <doc-path or backlog ref>." --as project:<slug>/agent
   ```
   When fixed or closed out, update `--status resolved` (or `wontfix`) with the commit SHA or rationale.

## 4. Wire Ongoing Habits Into the Workspace (First-Time Onboarding)

If the repository has an `AGENTS.md` (and does not already mention its `flapboard` project), add a brief 2–3 line note so future sessions know where this repo lives on `flapboard` and where absorbed requests go:

```markdown
## Flapboard

- Project slug: `<slug>` (`flapboard list --project <slug> --status open`).
- Absorb accepted incoming `flapboard` tickets into `<docs/roadmap.md or repo backlog path>` and update the ticket with status + link.
```

Keep it brief — full CLI patterns already ship in the global `flapboard` briefing and skill.

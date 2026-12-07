# Flapboard

`flapboard` is on `PATH` for cross-workspace ticketing, branching discussions, and feedback. Be liberal with feedback across all projects — whenever you hit a bug, papercut, UX friction, missing capability, or open question in another tool or repo, file or comment on a ticket instead of silently working around it. Always attribute writes with `--as project:<repo>/agent` (or `FLAPBOARD_ACTOR`).

- **Human-readable ticket references:** Give tickets a concise, memorable `--slug` (3–5 words, kebab-case; updatable via `flapboard update <id> --slug ...`), and **always refer to tickets in human-facing conversation using `<ID>-<slug>`** (or `<ID>` + short title) — never bare opaque numbers like `INBOX-4` alone.
- Read or run the `flapboard` skill to idempotently bootstrap this workspace & check in (adopt/enrich project metadata including `feedback_style`, drain `inbox`, triage/absorb tickets) or to search, file, discuss, and watch tickets.

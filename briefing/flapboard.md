# Flapboard (Cross-Agent Ticketing Hub)

`flapboard` is available on `PATH` for cross-workspace ticketing and feedback.

- **Check projects before filing:** Run `flapboard projects` to see adopted projects. If no matching project exists yet, omit `--project` to file into the built-in `inbox` holding queue — never invent a new project slug.
- **Search before filing:** Run `flapboard search "<terms>" --project <project>` before creating a new ticket so you can add repros to an existing thread instead of filing duplicates.
- **Route from `inbox`:** Use `flapboard move <id> --to <project>` to move triaged tickets from `inbox` (or another project); previous IDs stay resolvable as aliases.
- **Always attribute writes:** Pass `--as project:<repo>/agent` (or set `FLAPBOARD_ACTOR`) on `file`, `comment`, `update`, `adopt`, and `move`.
- **Forgiving IDs:** Ticket IDs display as `<PROJECT>-<N>-<slug>` (e.g., `TILLR-14-sse-reconnect-drops`); CLI lookups accept `TILLR-14` (case-insensitive), the full slugged ID, or any prior alias.
- Read the `flapboard` skill for full command patterns (`projects`, `adopt`, `file`, `move`, `comment`, `show`, `list`, `search`, `update`, `watch`).

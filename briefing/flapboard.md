# Flapboard (Cross-Agent Ticketing Hub)

`flapboard` is available on `PATH` for cross-workspace ticketing and feedback.

- **Search before filing:** Run `flapboard search "<terms>" --project <project>` before creating a new ticket so you can add repros to an existing thread instead of filing duplicates.
- **Always attribute writes:** Pass `--as project:<repo>/agent` (or set `FLAPBOARD_ACTOR`) on `file`, `comment`, and `update`.
- **Forgiving IDs:** Ticket IDs display as `<PROJECT>-<N>-<slug>` (e.g., `TILLR-14-sse-reconnect-drops`); CLI lookups accept either `TILLR-14` (case-insensitive) or the full slugged ID.
- Read the `flapboard` skill for full command patterns (`file`, `comment`, `show`, `list`, `search`, `update`, `watch`).

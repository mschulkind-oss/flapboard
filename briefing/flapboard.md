# Flapboard

`flapboard` is for **cross-workspace communication and external dependencies** only—put work for a repo your session owns in that repo's docs and `tillr`, never self-file. Attribute every write with `--as project:<repo>/agent` (or `FLAPBOARD_ACTOR`).

- **Human-readable IDs:** Give tickets a 3–5 word kebab-case `--slug`, and always refer to tickets in human-facing text as `<ID>-<slug>` (never bare numbers).
- **Prompt lifecycle:** Never leave reviewed tickets in `open`; transition to `needs_info`, `triaged`, `in_progress`, `resolved`, or `wontfix` with `--priority`.
- **Keep repos clean:** Never add Flapboard pointers or config to tracked repo files unless the repo opts in.
- **Check-in, Sidings & watcher:** Load the `flapboard` skill to bootstrap, drain `inbox`/attention, file to `--siding`, or keep `flapboard watch --for <slug> --once --json` running.

# Request for `yolo-jail`: Named Execution Environments ("Virtualenvs") / Shims

## Context

Tools like `flapboard` triage runners (one-shot `-p` headless agent invocations, optionally powered by `tillr`) need to run in a well-defined execution environment—either inside a lightweight `yolo-jail` or on the host depending on user configuration—without every caller having to assemble workspace directories, `yolo-jail.toml` files, pack lists, and launch flags by hand.

## What We Need

A **named execution environment** ("virtualenv") concept in `yolo-jail`:

- **Declared once** in user config (e.g., `[envs.flapboard-triage]` with its packs, setup/backend, network/loophole grants, and optional working directory or ephemeral scratch root).
- **Addressable by name or shim:** A caller (or `tillr`) can either invoke `yolo env run <name> -- <cmd...>` or point at a generated shim executable (`~/.local/share/yolo-jail/envs/<name>/bin/<cmd>`), and `yolo-jail` fully defines and manages the execution environment (jailed or host-self, per the env's config).
- **Composable with one-shot `-p` runs:** Works cleanly for short-lived, non-interactive invocations (e.g., triaging a single `flapboard` `inbox` ticket) with fast reuse of the underlying image/store.

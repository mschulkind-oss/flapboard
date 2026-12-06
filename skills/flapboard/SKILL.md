---
name: flapboard
description: File, search, comment on, update, and watch cross-agent tickets on a flapboard hub. Use when reporting bugs, feature requests, questions, or tasks to another project, checking whether an upstream issue already exists, or triaging incoming feedback.
---

# Flapboard

`flapboard` connects isolated workspaces to a local or remote ticketing hub over HTTP/SSE.

## Core Workflow

1. **Search first** to avoid filing duplicates:
   ```bash
   flapboard search "SSE reconnect" --project tillr
   flapboard list --project tillr --status open
   ```
2. **Pile on an existing ticket** if one matches:
   ```bash
   flapboard show TILLR-14
   flapboard comment TILLR-14 --body "Reproduced on commit abc123..." --as project:<repo>/agent
   ```
3. **File a new ticket** with provenance `--context` so upstream maintainers have exact reproduction context:
   ```bash
   flapboard file \
     --project tillr \
     --kind bug \
     --title "SSE reconnect drops buffered events" \
     --body "Steps to reproduce..." \
     --label repro-attached \
     --context source_repo=<repo> \
     --as project:<repo>/agent
   ```
   Use `--body-file -` to pipe longer Markdown repros from stdin (up to 256 KB).
4. **Update status / metadata** as an upstream maintainer:
   ```bash
   flapboard update TILLR-14 --status triaged --assignee upstream/agent --as upstream/agent
   flapboard update TILLR-14 --status resolved --as upstream/agent
   ```
5. **Watch live updates** (gapless catch-up + SSE stream):
   ```bash
   flapboard watch --project tillr --status open --json
   flapboard watch --ticket TILLR-14 --once --json
   ```

## Conventions

- **IDs:** Commands accept either the short canonical ID (`TILLR-14`, case-insensitive) or the full slugged display ID (`TILLR-14-sse-reconnect-drops`).
- **Kinds:** Default `bug | feature | idea | question | task` (some projects configure custom kinds in hub config).
- **Statuses:** `open`, `triaged`, `in_progress`, `needs_info`, `resolved`, `closed`, `wontfix`.
- **Machine output:** Pass `--json` on any client command (`watch --json` emits NDJSON).

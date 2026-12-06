---
name: flapboard
description: File, search, comment on, update, and watch cross-agent tickets on a flapboard hub. Use when reporting bugs, feature requests, questions, or tasks to another project, checking whether an upstream issue already exists, or triaging incoming feedback.
---

# Flapboard

`flapboard` connects isolated workspaces to a local or remote ticketing hub over HTTP/SSE.

## Core Workflow

1. **Check adopted projects** before filing or routing (and explicitly adopt new ones when needed):
   ```bash
   flapboard projects
   flapboard adopt tillr --name "Tillr" --description "Work queue and lane orchestrator" --as upstream/agent
   ```
2. **Search first** to avoid filing duplicates:
   ```bash
   flapboard search "SSE reconnect" --project tillr
   flapboard list --project tillr --status open
   ```
3. **Pile on an existing ticket** if one matches:
   ```bash
   flapboard show TILLR-14
   flapboard comment TILLR-14 --body "Reproduced on commit abc123..." --as project:<repo>/agent
   ```
4. **File a new ticket** with provenance `--context` so upstream maintainers have exact reproduction context (omit `--project` to file into the built-in `inbox` holding queue if no adopted project matches yet; never invent a new slug):
   ```bash
   flapboard file \
     --project tillr \
     --kind bug \
     --title "SSE reconnect drops buffered events" \
     --body "Steps to reproduce..." \
     --label repro-attached \
     --context source_repo=<repo> \
     --as project:<repo>/agent

   # Untargeted filing into the built-in inbox holding queue:
   flapboard file --kind bug --title "Audio device busy on wake" --as project:<repo>/agent
   ```
   Use `--body-file -` to pipe longer Markdown repros from stdin (up to 256 KB).
5. **Route and update status / metadata** as a triager or upstream maintainer:
   ```bash
   flapboard move INBOX-42 --to tillr --as upstream/agent
   flapboard update TILLR-14 --status triaged --assignee upstream/agent --as upstream/agent
   flapboard update TILLR-14 --status resolved --as upstream/agent
   ```
6. **Watch live updates** (gapless catch-up + SSE stream):
   ```bash
   flapboard watch --project tillr --status open --json
   flapboard watch --ticket TILLR-14 --once --json
   ```

## Conventions

- **Projects & `inbox`:** Projects are explicitly adopted via `flapboard adopt <slug>` (`project.yaml`) and are never auto-created on `file`. Run `flapboard projects` to see adopted projects; omit `--project` to file untargeted tickets into the built-in `inbox` holding queue, and use `flapboard move <id> --to <project>` to route them.
- **IDs & Aliases:** Commands accept either the short canonical ID (`TILLR-14`, case-insensitive), the full slugged display ID (`TILLR-14-sse-reconnect-drops`), or any prior ID preserved in `aliases` after `flapboard move` (e.g., `INBOX-42`).
- **Kinds:** Default `bug | feature | idea | question | task` (some projects configure custom kinds via `flapboard adopt --kind` or hub config).
- **Statuses:** `open`, `triaged`, `in_progress`, `needs_info`, `resolved`, `closed`, `wontfix`.
- **Machine output:** Pass `--json` on any client command (`watch --json` emits NDJSON).

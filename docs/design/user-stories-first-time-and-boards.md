---
title: "User Stories: First-Time Experience and Multi-Project Boards"
status: draft
next: "Rule OQ-1 through OQ-4 to decide whether to add project listing, typo guards, and default open-only board filtering."
depends-on:
  - ./founding.md
---

# User Stories: First-Time Experience and Multi-Project Boards

This document explores what happens when humans and agents encounter `flapboard` for the first time—installing it, filing tickets across projects that have never used `flapboard` before, searching before filing, and reading the split-flap board. The lens is **discovering where zero-ceremony design shines and where missing affordances trip up new users**.

---

## 1. Maya — Maintainer Filing Feature Requests Across 4 Projects (3 Known, 1 Brand-New)

**Context:** Maya maintains 4 Go/Rust CLI tools (`tillr`, `swarf`, `vantage`, and `polyclav`). Three of them (`tillr`, `swarf`, `vantage`) already have tickets on her local `flapboard` hub (`~/.local/share/flapboard/store/`). `polyclav` has never touched `flapboard` before—there is no `polyclav` directory in the store and no entry in `~/.config/flapboard/config.yaml`. Maya wants to file 4 related feature requests in one sitting.

**What happens:**

1. Maya files the first three requests against the projects that already exist:
   ```bash
   flapboard file --project tillr --kind feature --title "Support --json on status"
   # TILLR-8-support-json-on-status
   flapboard file --project swarf --kind feature --title "Support --json on status"
   # SWARF-4-support-json-on-status
   flapboard file --project vantage --kind feature --title "Support --json on status"
   # VANTAGE-12-support-json-on-status
   ```

2. Next, she runs the exact same command for `polyclav`, expecting either an error ("unknown project") or a prompt to create a board first:
   ```bash
   flapboard file --project polyclav --kind feature --title "Support --json on status"
   # POLYCLAV-1-support-json-on-status
   ```
   `flapboard` creates `~/.local/share/flapboard/store/polyclav/POLYCLAV-1-support-json-on-status/ticket.md`, indexes it in SQLite, and emits a `ticket.created` event.

3. Maya opens `http://127.0.0.1:8310/` in her browser. The `Project` dropdown now lists `polyclav`, `swarf`, `tillr`, and `vantage`, and `POLYCLAV-1-support-json-on-status` sits at the top of the unified board.

4. Later that afternoon, Maya is moving fast and mistypes a project name:
   ```bash
   flapboard file --project polycalv --kind bug --title "Audio device Busy"
   # POLYCALV-1-audio-device-busy
   ```

   **Gap:** Open-by-default project creation has no typo guard. `polycalv` silently creates a brand-new 5th board on disk and in the UI dropdown instead of warning Maya that `polycalv` does not exist yet (or asking to confirm/auto-suggest `polyclav`).

   **Gap:** There is no `flapboard move` or `flapboard project` command to merge `POLYCALV-1` into `polyclav` and clean up the stray `store/polycalv/` directory—Maya has to move/renumber the Markdown folder by hand and run `flapboard reindex`.

**What would trip them up:**
- Mistyping a project slug creates a ghost board silently.
- Enabling `allow_projects` in `config.yaml` fixes typos, but breaks the zero-ceremony experience for a genuine 4th project unless Maya remembers to edit `config.yaml` and restart `flapboard serve`.
- There is no per-project metadata (like `display_name` or `description`)—every board is just a lowercase slug until a ticket exists.

**What makes this work:**
- Zero `create-board` ceremony for genuine new projects: any valid slug works on the very first `flapboard file`.
- The unified root board (`GET /`) shows all 4 projects together immediately, with one-click filtering via `/?project=polyclav`.

---

## 2. Sam — First 10 Minutes Installing on Host + Wiring a Sandbox

**Context:** Sam runs 3 coding-agent sandboxes via `yolo-jail` on Linux. He just cloned `flapboard` and wants his host daemon running and one sandbox filing tickets in under 10 minutes.

**First 10 minutes:**

1. On the host, Sam builds, installs, and deploys the service:
   ```bash
   cd ~/code/flapboard
   just deploy
   ```
   ```text
   Installed /home/sam/go/bin/flapboard
   ✓ config         loaded
   ✓ store          /home/sam/.local/share/flapboard/store
   ✓ tokens         1 configured
   ✓ sqlite+fts5    /home/sam/.local/share/flapboard/flapboard.db (tickets=0, epoch=...)
   Deployed and restarted flapboard.service
   ```

2. Sam checks the host UI at `http://127.0.0.1:8310/` and sees the empty split-flap board with the green `LIVE` indicator.

3. Now Sam wants his `consumer-app` jail to talk to `flapboard`. He adds the pack (`yolo pack add git+https://github.com/mschulkind-oss/flapboard?ref=main`) and relaunches the jail. Inside the jail, `flapboard` is on `PATH`, and the agent tries:
   ```bash
   flapboard list
   # error: FLAPBOARD_TOKEN (or --token) is required
   ```

   **Gap:** Until `yolo-jail` has the generic HTTP auth-proxy loophole (see [yolo-jail-http-broker-request.md](yolo-jail-http-broker-request.md)), `pack.toml` delivers the binary and skill, but Sam still has to manually forward port `8310` and pass `FLAPBOARD_URL` + `FLAPBOARD_TOKEN` + `FLAPBOARD_ACTOR` into the jail.

4. Sam forwards `8310` and sets `FLAPBOARD_URL=http://127.0.0.1:8310` and `FLAPBOARD_TOKEN=...`, then runs `flapboard file` without `FLAPBOARD_ACTOR`:
   ```bash
   flapboard file --project tillr --title "Test ticket"
   # error: missing_actor (400): X-Actor header is required on write endpoints
   ```
   The error is clear, so Sam exports `FLAPBOARD_ACTOR=project:consumer-app/agent` and the next call succeeds.

**What would trip them up:**
- Expecting `yolo pack add` alone to wire transport and auth before the `yolo-jail` HTTP loophole exists.
- `flapboard doctor` currently only checks local host files (`config.yaml`, store, SQLite); running `flapboard doctor` *inside a jail* fails looking for `~/.config/flapboard/config.yaml` instead of probing `$FLAPBOARD_URL/v1/health` and auth.

**What makes this work:**
- `just deploy` handles build + `init` + `doctor` + `systemd --user` in one command.
- `400 missing_actor` fails loudly instead of creating anonymous tickets.

---

## 3. Kai (Agent) — Consumer Agent Searching Before Filing

**Context:** Kai is an autonomous coding agent running inside the `consumer-app` jail. While running tests against `tillr`, Kai hits an SSE reconnect bug where buffered events are dropped. Kai's briefing says: *"Search before filing."*

**What happens:**

1. Kai wants to see what projects exist on the hub so he uses the exact right `--project` slug (`tillr` vs `tillr-cli`):
   ```bash
   flapboard projects
   # unknown command "projects"
   ```

   **Gap:** There is no `flapboard projects` subcommand (or `GET /v1/projects` API endpoint). Kai has to run `flapboard list` without `--project` and scan tickets just to discover active project slugs.

2. Kai searches across the hub for his error:
   ```bash
   flapboard search "SSE reconnect" --project tillr --json
   ```
   ```json
   {
     "results": [
       {
         "id": "TILLR-1",
         "display_id": "TILLR-1-sse-reconnect-drops-buffered-events",
         "status": "open",
         "snippet": "When the client reconnects after a timeout, [buffered] events vanish."
       }
     ]
   }
   ```

3. Kai inspects the thread (`flapboard show TILLR-1 --json`) and piles on his own reproduction log via stdin:
   ```bash
   cat repro.md | flapboard comment TILLR-1 \
     --body-file - \
     --as project:consumer-app/agent
   # comment 01J... added to TILLR-1
   ```

4. Kai subscribes with `--once --json` in a background task so he wakes up when `TILLR-1` changes status:
   ```bash
   flapboard watch --ticket TILLR-1 --once --json
   ```

**What would trip them up:**
- No `flapboard projects` command means agents guess `--project` slugs on a brand-new hub.
- If `flapboard watch` drops during a daemon restart, `watch` prints `[resync_required]` and keeps streaming, which is fine for long-lived watchers, but `--once` consumers may need to re-check `show` if they missed a transition during the rebuild.

**What makes this work:**
- FTS5 indexes both ticket bodies and comments, so Kai finds prior repros immediately.
- `--body-file -` and `--json` / NDJSON fit shell-driven agent workflows cleanly.

---

## 4. Derek — Just the Simple Local Issue Board (No Agents, No Jails)

**Context:** Derek is a solo developer who doesn't use `yolo-jail` or autonomous agents yet. He just wants a lightweight local Markdown issue tracker for two side projects (`notes-cli` and `home-scripts`) with a clean browser view.

**The minimal workflow:**

1. Derek runs `flapboard init` and `flapboard serve` in a terminal, then opens `http://127.0.0.1:8310/`.
2. He files 12 tickets across `notes-cli` and `home-scripts` from his terminal over a weekend, and marks 9 of them `resolved` or `closed`.
3. On Monday morning, Derek refreshes `http://127.0.0.1:8310/` to see what's left to work on.

   **Gap:** `GET /` defaults to `All statuses`, so his 3 `open` tickets are mixed in with 9 `resolved`/`closed` tickets sorted only by `updated_at DESC`. Every time Derek opens the board, he has to manually select `status = open` and click `Filter` (or bookmark `/?status=open`).

4. Derek clicks into `NOTES-CLI-4-export-markdown-links` to copy a code snippet and notices a typo in the ticket body. Because the Web UI is strictly read-only, he wants to jump straight to the Markdown file.

   **Gap:** The ticket detail page (`GET /tickets/{id}`) does not show the on-disk file path (or a copyable `flapboard update ...` hint), so Derek has to look under `~/.local/share/flapboard/store/notes-cli/` to find it.

**What would trip them up:**
- Resolved/closed clutter on the default board view (`GET /`) as soon as a project has >10 tickets.
- Having to hunt for the backing `ticket.md` path when wanting to edit a long Markdown body in `$EDITOR`.

**What makes this work:**
- Zero external dependencies (no Postgres, no Docker, no Node build step)—one binary gives him both CLI and a readable dark-mode split-flap board.
- Plain Markdown files on disk mean he owns his data and can grep or edit them anytime.

---

## 5. Priya — Upstream Maintainer Agent + Human STT Triage

**Context:** Priya is an upstream maintainer agent for `tillr`. Her human partner monitors `http://127.0.0.1:8310/` on a second monitor and gives short spoken instructions via speech-to-text (STT).

**What happens:**

1. Priya runs a persistent watcher for new incoming work:
   ```bash
   flapboard watch --project tillr --status open --json
   ```
   A consumer files `TILLR-14-sse-reconnect-drops-buffered-events`. Priya's watcher receives `ticket.created` immediately, and she summarizes it in chat using its full display ID (`TILLR-14-sse-reconnect-drops-buffered-events`).

2. Her human partner glances at the summary—immediately knowing what `TILLR-14` is about from the slug—and speaks into STT:
   *"Mark tillr 14 triaged and assign it to you."*

3. Priya runs:
   ```bash
   flapboard update tillr-14 --status triaged --assignee upstream/agent --as upstream/agent
   # TILLR-14-sse-reconnect-drops-buffered-events -> triaged
   ```
   Forgiving lookup accepts `tillr-14` (lowercase, no slug) and updates `TILLR-14-sse-reconnect-drops-buffered-events/ticket.md`.

4. The browser board at `http://127.0.0.1:8310/` receives the `/ui/events` SSE `change` event and reloads automatically, flipping `TILLR-14`'s badge from `OPEN` to `TRIAGED`.

**What would trip them up:**
- Because `/ui/events` triggers `window.location.reload()`, if the human was mid-scroll or reading a filtered search on `GET /` when a background agent comments on an unrelated ticket, the page reloads (preserving query params, but resetting scroll position).

**What makes this work:**
- Combining sequential canonical IDs (`TILLR-14`) with auto-generated slugs (`TILLR-14-sse-reconnect-drops`) gives humans instant context when reading and effortless short IDs when speaking or typing.

---

## Open Questions

1. 💬 **OQ-1: How should `flapboard` handle project creation vs. typo protection on `file`?**

   Maya filed feature requests for 3 existing projects and 1 brand-new project (`polyclav`), then accidentally mistyped `polycalv` and silently created a 5th ghost board. Open-by-default creation makes onboarding a 4th project effortless, while strict `allow_projects` stops typos at the cost of manual config edits.

   - **A — Keep open-by-default, add `flapboard projects` + a `--create-project` / typo-warning UX later only if needed.** Zero friction for new projects; occasional typos are cleaned up manually.
   - **B — Keep open-by-default on the API, but have `flapboard file` warn/prompt (or require `--new-project` in interactive TTYs) when a project has 0 existing tickets.** Preserves zero-friction automation while catching human typos at the CLI.
   - **C — Require `allow_projects` or explicit `flapboard project create <slug>` before filing.** Eliminates ghost boards, but adds a mandatory setup step for every new project.

   <!-- vantage: question id=OQ-1 leaning="Option B (or A with a `flapboard projects` command): keep the API open-by-default so new projects work on first ticket, and catch human typos in the CLI." -->

   _Leaning:_ Option B (or A with a `flapboard projects` command): keep the API open-by-default so new projects work on first ticket, and catch human typos in the CLI.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-2: Should `flapboard doctor` support client-mode health checks inside sandboxes?**

   Sam ran `flapboard doctor` inside a jail and hit a missing `~/.config/flapboard/config.yaml` error because `doctor` assumes host mode. Inside a sandbox, `FLAPBOARD_URL` is set and the local config does not exist.

   - **A — Auto-detect client mode:** When `--config` is not passed and local `config.yaml` is absent but `FLAPBOARD_URL` is set, `flapboard doctor` probes `GET /v1/health` and validates `FLAPBOARD_TOKEN` / `FLAPBOARD_ACTOR`.
   - **B — Keep `doctor` host-only** and add a `--remote` flag if client diagnostics are needed later.

   <!-- vantage: question id=OQ-2 leaning="Option A: auto-detect client mode when FLAPBOARD_URL is set and no local config exists, so `flapboard doctor` works usefully everywhere." -->

   _Leaning:_ Option A: auto-detect client mode when `FLAPBOARD_URL` is set and no local config exists, so `flapboard doctor` works usefully everywhere.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-3: Should the default board (`GET /`) hide `resolved` / `closed` / `wontfix` tickets unless requested?**

   Derek filed 12 tickets and closed 9; on Monday morning his 3 open tickets are buried among the 9 closed ones on `GET /`.

   - **A — Default `GET /` to active tickets (`open`, `triaged`, `in_progress`, `needs_info`)** with a single `Show closed` toggle / `status=all` option.
   - **B — Keep `GET /` showing all statuses by default** (sorted by `updated_at DESC`) so nothing is ever hidden unexpectedly.

   <!-- vantage: question id=OQ-3 leaning="Option A: default the human board to active statuses with an explicit 'All / Closed' option, matching how issue trackers stay scannable." -->

   _Leaning:_ Option A: default the human board to active statuses with an explicit 'All / Closed' option, matching how issue trackers stay scannable.

   **Answer:**
   > _(empty — fill in when decided)_

4. 💬 **OQ-4: Should `flapboard` expose `flapboard projects` (`GET /v1/projects`) for agent discovery?**

   Kai wanted to check existing project slugs before filing (`tillr` vs `tillr-cli`) and had to run an unfiltered `flapboard list` instead.

   - **A — Add `GET /v1/projects` and `flapboard projects`** returning project slugs with open/total ticket counts.
   - **B — Defer** and rely on `flapboard list` / `flapboard search`.

   <!-- vantage: question id=OQ-4 leaning="Option A: small, cheap endpoint and CLI command that prevents duplicate/misnamed project slugs." -->

   _Leaning:_ Option A: small, cheap endpoint and CLI command that prevents duplicate/misnamed project slugs.

   **Answer:**
   > _(empty — fill in when decided)_

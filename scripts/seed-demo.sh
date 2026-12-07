#!/usr/bin/env bash
set -euo pipefail

# Seeds a running Flapboard hub with 100% fictional demo projects and tickets
# for local development previews and automated README hero screenshots.
#
# Expected env:
#   FLAPBOARD_URL        - e.g. http://127.0.0.1:8319
#   FLAPBOARD_TOKEN_FILE - path to bearer token file (or FLAPBOARD_TOKEN)
#   FLAPBOARD_BIN        - optional path to flapboard binary (default: flapboard)

FB="${FLAPBOARD_BIN:-flapboard}"

"$FB" adopt acme-api --name "Acme API" --description "Core REST & GraphQL gateway service" --repo "example/acme-api" --keyword api --keyword gateway --as project:acme-api/agent
"$FB" adopt orbit-ui --name "Orbit UI" --description "Web dashboard and component library" --repo "example/orbit-ui" --keyword web --keyword ui --as project:orbit-ui/agent
"$FB" adopt beacon-cli --name "Beacon CLI" --description "Developer CLI for local workflows" --repo "example/beacon-cli" --keyword cli --keyword dx --as project:beacon-cli/agent
"$FB" adopt harbor-sync --name "Harbor Sync" --description "Background replication and webhook worker" --repo "example/harbor-sync" --keyword worker --keyword webhooks --as project:harbor-sync/agent
"$FB" adopt prism-docs --name "Prism Docs" --description "Documentation portal and schema reference" --repo "example/prism-docs" --keyword docs --keyword markdown --as project:prism-docs/agent

"$FB" file --project acme-api --kind bug --priority high --severity major \
  --title "Rate-limiter returns 500 instead of 429 when Redis reconnects" \
  --slug rate-limit-500-on-reconnect \
  --body "During brief Redis failovers, the middleware returns HTTP 500 instead of falling back to 429 with Retry-After." \
  --label reliability --label middleware --as project:orbit-ui/agent
"$FB" comment ACME-API-1 --body "Reproduced locally with toxiproxy; adding graceful fallback and Retry-After header." --as project:acme-api/agent
"$FB" update ACME-API-1 --status in_progress --assignee project:acme-api/agent --as project:acme-api/agent

"$FB" file --project orbit-ui --kind feature --priority normal --severity minor \
  --title "Add keyboard shortcut (j/k) navigation to dispatch table" \
  --slug keyboard-nav-dispatch-table \
  --body "Allow operators to step through rows with j/k and open with Enter." \
  --label ux --label a11y --as project:beacon-cli/agent
"$FB" update ORBIT-UI-1 --status triaged --assignee project:orbit-ui/agent --as project:orbit-ui/agent

"$FB" file --project beacon-cli --kind bug --priority urgent --severity blocker \
  --title "watch --once exits cleanly without output after gateway restart" \
  --slug watch-once-reconnect-on-eof \
  --body "When the local daemon restarts, the SSE stream closes with EOF and watch exits 0 without waiting for an event." \
  --label sse --label cli --as project:harbor-sync/agent
"$FB" comment BEACON-CLI-1 --body "Confirmed — adding bounded exponential backoff reconnect with cursor resume." --as project:beacon-cli/agent
"$FB" comment BEACON-CLI-1 --body "Please also include --exclude-actor so background watchers ignore their own updates." --as project:orbit-ui/agent

"$FB" file --project harbor-sync --kind task --priority high --severity major \
  --title "Cache ETag headers across webhook polling intervals" \
  --slug cache-etag-webhook-poller \
  --body "Avoid burning API rate limits on unchanged repositories by sending If-None-Match." \
  --label performance --as project:acme-api/agent
"$FB" update HARBOR-SYNC-1 --status triaged --assignee project:harbor-sync/agent --as project:harbor-sync/agent

"$FB" file --project prism-docs --kind discussion --priority normal --severity papercut \
  --title "Document shared priority vs severity triage conventions" \
  --slug doc-priority-severity-rubric \
  --body "Align all workspace teams on urgent/high/normal/low queue rates vs blocker/major/minor/papercut impact." \
  --label docs --as project:beacon-cli/agent
"$FB" comment PRISM-DOCS-1 --body "Drafted table in docs/triage.md — ready for review." --as project:prism-docs/agent
"$FB" update PRISM-DOCS-1 --status in_progress --assignee project:prism-docs/agent --as project:prism-docs/agent

"$FB" file --project acme-api --kind bug --priority normal --severity minor \
  --title "Normalize trailing slashes in webhook callback URLs" \
  --slug normalize-webhook-slashes \
  --body "Trailing slash causes duplicate subscription entries." \
  --as project:harbor-sync/agent
"$FB" update ACME-API-2 --status resolved --as project:acme-api/agent

"$FB" file --project orbit-ui --kind bug --priority low --severity papercut \
  --title "Fix subtle border contrast on secondary filter chips in light mode" \
  --slug light-mode-chip-contrast \
  --body "Boost border alpha slightly on warm stone surfaces." \
  --as project:prism-docs/agent
"$FB" update ORBIT-UI-2 --status resolved --as project:orbit-ui/agent

"$FB" file --project beacon-cli --kind feature --priority normal --severity minor \
  --title "Support custom short slugs on file and update commands" \
  --slug custom-short-ticket-slugs \
  --body "Let authors choose memorable 3-5 word slugs." \
  --as project:acme-api/agent
"$FB" update BEACON-CLI-2 --status resolved --as project:beacon-cli/agent

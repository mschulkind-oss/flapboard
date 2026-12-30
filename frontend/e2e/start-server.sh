#!/bin/sh
# Playwright webServer: seeds a throwaway store, starts flapboard serve, and enriches it with
# dependency edges, a siding ticket, a live survey, and a Markdown-formatted comment so every
# Web UI route renders real populated data during E2E tests.
#
# Seed-before-serve: all seeding runs against a temporary hub on a separate ephemeral port. That
# hub is shut down (kill + wait) before the E2E hub starts on $port, so the served hub never races
# the seeding writes.
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
cd "$here/../.."
# Ambient FLAPBOARD_TOKEN/FLAPBOARD_URL would override the throwaway store's token and hub URL;
# clear them so every seeding call and the served hub use only this store's token file.
unset FLAPBOARD_TOKEN FLAPBOARD_URL
store=.e2e-store
port="${FLAPBOARD_E2E_PORT:-8317}"
# Fixed reference time for seeded timestamps, so visual baselines are byte-stable across runs.
seed_at="${FLAPBOARD_E2E_SEED_AT:-2026-12-20T12:00:00Z}"
pid=""
seed_pid=""
trap 'kill "$seed_pid" "$pid" 2>/dev/null || true' EXIT INT TERM

wait_healthy() {
  i=0
  until node -e "fetch('$1/v1/health').then((r) => process.exit(r.ok ? 0 : 1), () => process.exit(1))"; do
    i=$((i + 1))
    if [ "$i" -ge 240 ]; then
      echo "flapboard did not become healthy at $1" >&2
      exit 1
    fi
    sleep 0.25
  done
}

rm -rf "$store"
mkdir -p "$store"
./flapboard seed-demo --config "$store/config.yaml" --init-if-missing --at "$seed_at"
printf '%s\n' "$seed_at" > "$store/seeded-at"
FLAPBOARD_TOKEN_FILE="$store/token"
export FLAPBOARD_TOKEN_FILE

# Temporary seed hub on a free ephemeral port (never the E2E port).
seed_port="$(node -e "const s = require('net').createServer(); s.listen(0, '127.0.0.1', () => { process.stdout.write(String(s.address().port)); s.close() })")"
url="http://127.0.0.1:$seed_port"
./flapboard serve --config "$store/config.yaml" --bind "127.0.0.1:$seed_port" &
seed_pid=$!
wait_healthy "$url"
tok="$(cat "$store/token")"

./flapboard update ACME-1 --url "$url" --as e2e --depends-on ACME-2
./flapboard update ACME-3 --url "$url" --as e2e --depends-on ACME-1
./flapboard file --siding sqlite --kind bug --title "WAL checkpoint stalls under concurrent readers" --body "Observed under heavy read bursts." --url "$url" --as e2e
./flapboard survey --project acme-api --to acme-api,beacon-cli,orbit-ui --title "Q4 webhook deprecation readiness" --body "Confirm readiness for v2 webhooks." --url "$url" --as e2e
./flapboard comment ACME-1 --url "$url" --as e2e --body '**Confirmed** in `internal/webhooks/deliver.go`:

```go
req.Header.Set("X-Acme-Signature", sig)
```

cc @acme-api'
./flapboard pr create ACME-2 --repo acme/api --base main --head fix/retries --title "Fix webhook retry header" --body "Preserves X-Acme-Signature on 307 redirects." --url "$url" --as e2e

# Needs You fixtures (appended so existing demo IDs stay stable). Open decision/approval/action
# requests span two managed projects; one is self-filed; priorities and ranks are fixed so the
# queue order is deterministic. Each `matrix:` request backs one browser response flow; its display
# ID is written to $store/needs-you-ids as `<key> <ID>` for the Playwright spec.
# --body is explicit and stdin is /dev/null: without --body, `file` reads stdin to EOF, which would
# block forever under the Playwright webServer's open stdin.
file_req() {
  ./flapboard file --token "$tok" --url "$url" --body "Seeded for the Needs You e2e." "$@" </dev/null
}
file_req --request action --project acme-api --title "Rotate webhook signing key" --priority high --human-rank 2 --as project:acme-api >/dev/null
file_req --request decision --project acme-api --title "Pick retry backoff ceiling" --priority high --human-rank 5 --as e2e >/dev/null
file_req --request approval --project acme-api --title "Approve retry header change" --priority high --as e2e >/dev/null
file_req --request decision --project beacon-cli --title "Choose --json default shape" --priority urgent --human-rank 1 --as e2e >/dev/null
file_req --request action --project beacon-cli --title "Publish CLI release notes" --priority normal --as e2e >/dev/null
: > "$store/needs-you-ids"
matrix() {
  id="$(file_req --request "$2" --project beacon-cli --title "matrix: $1" --as e2e)"
  printf '%s %s\n' "$1" "$id" >> "$store/needs-you-ids"
  printf '%s\n' "$id"
}
matrix answer decision >/dev/null
matrix approve approval >/dev/null
matrix refuse approval >/dev/null
matrix changes approval >/dev/null
matrix comment approval >/dev/null
matrix done action >/dev/null
matrix wontdo action >/dev/null
reopen_id="$(matrix reopen action)"
./flapboard comment "$reopen_id" --url "$url" --token "$tok" --as e2e --response completed --respondent human --body "Completed before reopen" >/dev/null

# Roadmap fixtures. Canonical snapshots are written directly (no sharing.yaml, no git checkout);
# the remote reindex below loads them via LoadRoadmapSnapshot/UpsertRoadmapSnapshot, which keeps
# both synced_at timestamps verbatim. acme-api is published (seed_at); beacon-cli stays unpublished
# (zero PublishedAt).
mkdir -p "$store/store/acme-api/snapshots" "$store/store/beacon-cli/snapshots"
cat > "$store/store/acme-api/snapshots/roadmap.json" <<EOF
{
  "project": "acme-api",
  "content_hash": "e2e-acme-api-roadmap-v1",
  "synced_at": "$seed_at",
  "entries": [
    {
      "repo_key": "acme-corp/acme-api",
      "roadmap_path": "docs/roadmap.md",
      "section": "Now",
      "section_slug": "now",
      "title": "Signed webhook retries across redirects",
      "item_slug": "signed-webhook-retries",
      "status": "in_progress",
      "priority": "high",
      "visibility": "public",
      "synced_at": "$seed_at"
    }
  ]
}
EOF
cat > "$store/store/beacon-cli/snapshots/roadmap.json" <<'EOF'
{
  "project": "beacon-cli",
  "content_hash": "e2e-beacon-cli-roadmap-v1",
  "synced_at": "0001-01-01T00:00:00Z",
  "entries": [
    {
      "repo_key": "acme-corp/beacon-cli",
      "roadmap_path": "docs/roadmap.md",
      "section": "Later",
      "section_slug": "later",
      "title": "Shell completions for zsh and fish",
      "item_slug": "shell-completions",
      "status": "planned",
      "priority": "normal",
      "visibility": "public",
      "synced_at": "0001-01-01T00:00:00Z"
    }
  ]
}
EOF

# Two GitHub-sourced tickets (appended after the existing demo IDs) for the two-ticket c1 outbox
# independence check. external_ref is inserted into the canonical front matter before created_at.
attach_github_ref() {
  f="$(ls "$store"/store/"$1"/"$2"-*/ticket.md)"
  awk -v key="$3" -v url="$4" '
    /^created_at:/ && !done {
      print "external_ref:"; print "    adapter: github"; print "    kind: issue"
      print "    key: " key; print "    url: " url; print "    state: open"; done = 1
    }
    { print }' "$f" > "$f.tmp" && mv "$f.tmp" "$f"
}
ref_a="$(./flapboard file --force --project orbit-ui --kind bug --title "Outbox reply A: focus ring lost on modal close" --body "Seeded for the outbox independence e2e." --url "$url" --token "$tok" --as e2e </dev/null | head -n 1 | cut -d' ' -f1 | cut -d- -f1-2)"
ref_b="$(./flapboard file --force --project harbor-sync --kind bug --title "Outbox reply B: multipart retry stalls on 503" --body "Seeded for the outbox independence e2e." --url "$url" --token "$tok" --as e2e </dev/null | head -n 1 | cut -d' ' -f1 | cut -d- -f1-2)"
attach_github_ref orbit-ui "$ref_a" "acme-corp/orbit-ui#412" "https://github.com/acme-corp/orbit-ui/issues/412"
attach_github_ref harbor-sync "$ref_b" "acme-corp/harbor-sync#88" "https://github.com/acme-corp/harbor-sync/issues/88"

./flapboard reindex --url "$url" --token "$tok"

# Pending policy proposal on acme-api.
curl -fsS -X POST "$url/v1/policy/proposals" \
  -H "Authorization: Bearer $tok" -H "X-Actor: e2e" -H "Content-Type: application/json" \
  -d '{"project":"acme-api","title":"Keep signatures across redirects","rationale":"Webhook retries must re-attach X-Acme-Signature after 307.","changes":{"rules":[{"effect":"allow","action":"ticket.update"}]}}' >/dev/null

# Each GitHub-sourced ticket gets its first public reply (c1); both share the same c1 ID on distinct tickets.
./flapboard comment "$ref_a" --public --url "$url" --token "$tok" --as e2e --body "Reproduced on the modal close path; patch queued for review." >/dev/null
./flapboard comment "$ref_b" --public --url "$url" --token "$tok" --as e2e --body "Reproduced with a 503 from the multipart upload endpoint." >/dev/null

# Seeding is complete: shut the temporary hub down cleanly before serving the E2E port.
kill "$seed_pid" 2>/dev/null || true
wait "$seed_pid" 2>/dev/null || true
seed_pid=""

./flapboard serve --config "$store/config.yaml" --bind "127.0.0.1:$port" &
pid=$!
wait_healthy "http://127.0.0.1:$port"
wait "$pid"

#!/bin/sh
# Playwright webServer: seeds a throwaway store, starts flapboard serve, and enriches it with
# dependency edges, a siding ticket, a live survey, and a Markdown-formatted comment so every
# Web UI route renders real populated data during E2E tests.
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
cd "$here/../.."
store=.e2e-store
port="${FLAPBOARD_E2E_PORT:-8317}"
# Fixed reference time for seeded timestamps, so visual baselines are byte-stable across runs.
seed_at="${FLAPBOARD_E2E_SEED_AT:-2026-12-20T12:00:00Z}"
rm -rf "$store"
mkdir -p "$store"
./flapboard seed-demo --config "$store/config.yaml" --init-if-missing --at "$seed_at"
printf '%s\n' "$seed_at" > "$store/seeded-at"
./flapboard serve --config "$store/config.yaml" --bind "127.0.0.1:$port" &
pid=$!
trap 'kill $pid 2>/dev/null || true' EXIT INT TERM
i=0
until node -e "fetch('http://127.0.0.1:$port/v1/health').then((r) => process.exit(r.ok ? 0 : 1), () => process.exit(1))"; do
  i=$((i + 1))
  if [ "$i" -ge 240 ]; then
    echo "flapboard did not become healthy on port $port" >&2
    exit 1
  fi
  sleep 0.25
done
url="http://127.0.0.1:$port"
FLAPBOARD_TOKEN_FILE="$store/token" ./flapboard update ACME-1 --url "$url" --as e2e --depends-on ACME-2
FLAPBOARD_TOKEN_FILE="$store/token" ./flapboard update ACME-3 --url "$url" --as e2e --depends-on ACME-1
FLAPBOARD_TOKEN_FILE="$store/token" ./flapboard file --siding sqlite --kind bug --title "WAL checkpoint stalls under concurrent readers" --body "Observed under heavy read bursts." --url "$url" --as e2e
FLAPBOARD_TOKEN_FILE="$store/token" ./flapboard survey --project acme-api --to acme-api,beacon-cli,orbit-ui --title "Q4 webhook deprecation readiness" --body "Confirm readiness for v2 webhooks." --url "$url" --as e2e
FLAPBOARD_TOKEN_FILE="$store/token" ./flapboard comment ACME-1 --url "$url" --as e2e --body '**Confirmed** in `internal/webhooks/deliver.go`:

```go
req.Header.Set("X-Acme-Signature", sig)
```

cc @acme-api'
FLAPBOARD_TOKEN_FILE="$store/token" ./flapboard pr create ACME-2 --repo acme/api --base main --head fix/retries --title "Fix webhook retry header" --body "Preserves X-Acme-Signature on 307 redirects." --url "$url" --as e2e
# Needs You fixtures (appended so existing demo IDs stay stable). Open decision/approval/action
# requests span two managed projects; one is self-filed; priorities and ranks are fixed so the
# queue order is deterministic. Each `matrix:` request backs one browser response flow; its display
# ID is written to $store/needs-you-ids as `<key> <ID>` for the Playwright spec.
tok="$(cat "$store/token")"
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
wait "$pid"

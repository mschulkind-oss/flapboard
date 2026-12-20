#!/bin/sh
# Playwright webServer: seeds a throwaway store, starts flapboard serve, and adds two dependency
# edges: ACME-1 depends on ACME-2, and ACME-3 depends on ACME-1 (so ACME-1 blocks ACME-3).
# Then stays in the foreground until stopped.
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
cd "$here/../.."
store=.e2e-store
port="${FLAPBOARD_E2E_PORT:-8317}"
rm -rf "$store"
mkdir -p "$store"
./flapboard seed-demo --config "$store/config.yaml" --init-if-missing
date -u +%Y-%m-%dT%H:%M:%SZ > "$store/seeded-at"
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
FLAPBOARD_TOKEN_FILE="$store/token" ./flapboard update ACME-1 --url "http://127.0.0.1:$port" --as e2e --depends-on ACME-2
FLAPBOARD_TOKEN_FILE="$store/token" ./flapboard update ACME-3 --url "http://127.0.0.1:$port" --as e2e --depends-on ACME-1
wait "$pid"

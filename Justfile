default:
    @just --list

setup:
    go mod download

build:
    go build -trimpath -o flapboard ./cmd/flapboard

# Install the host binary into $GOBIN/<name> (default flapboard; falls back to $GOPATH/bin).
# Host-only: refuses inside a yolo-jail so an in-jail build never shadows the host/pack binary.
install name="flapboard":
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -n "${YOLO_VERSION:-}" ]; then
        echo "✗ 'just install' is host-only — refusing inside a jail (YOLO_VERSION set)." >&2
        echo "  To test changes here, run 'just build' or 'just dev'." >&2
        echo "  To install on the host, run 'just install' or 'just deploy' on the host." >&2
        exit 1
    fi
    gobin="$(go env GOBIN)"
    if [ -z "$gobin" ]; then
        gobin="$(go env GOPATH)/bin"
    fi
    mkdir -p "$gobin"
    go build -trimpath -o "$gobin/{{name}}" ./cmd/flapboard
    echo "Installed $gobin/{{name}}"

# Install the host binary, initialize config if missing, and install/restart the user systemd service.
deploy name="flapboard": (install name)
    #!/usr/bin/env bash
    set -euo pipefail
    gobin="$(go env GOBIN)"
    if [ -z "$gobin" ]; then
        gobin="$(go env GOPATH)/bin"
    fi
    bin="$gobin/{{name}}"
    "$bin" init >/dev/null
    "$bin" doctor
    if command -v systemctl >/dev/null 2>&1; then
        unit_dir="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
        mkdir -p "$unit_dir"
        sed "s|@BIN@|$bin|g" contrib/flapboard.service > "$unit_dir/{{name}}.service"
        systemctl --user daemon-reload
        systemctl --user enable --now "{{name}}.service"
        systemctl --user restart "{{name}}.service"
        systemctl --user is-active --quiet "{{name}}.service"
        cfg_file="${XDG_CONFIG_HOME:-$HOME/.config}/flapboard/config.yaml"
        bind_addr="$(awk -F': ' '/^bind_addr:/ {print $2; exit}' "$cfg_file" 2>/dev/null | tr -d '"' | tr -d "'" | xargs || true)"
        bind_addr="${bind_addr:-127.0.0.1:8311}"
        bind_addr="${bind_addr/#0.0.0.0:/127.0.0.1:}"
        bind_addr="${bind_addr/#:/127.0.0.1:}"
        health_url="http://${bind_addr}/v1/health"
        health_ok=0
        last_health=""
        for _ in $(seq 1 40); do
            if health_json="$(curl -fsS "$health_url" 2>/dev/null)"; then
                last_health="$health_json"
                if command -v jq >/dev/null 2>&1; then
                    if printf '%s' "$health_json" | jq -e '.epoch | strings | length > 0' >/dev/null 2>&1; then
                        health_ok=1
                        break
                    fi
                elif printf '%s' "$health_json" | grep -Eq '"epoch"[[:space:]]*:[[:space:]]*"[^"]+"'; then
                    health_ok=1
                    break
                fi
            fi
            sleep 0.25
        done
        if [ "$health_ok" -ne 1 ]; then
            echo "✗ {{name}}.service failed /v1/health verification at $health_url (last response: ${last_health:-none})" >&2
            systemctl --user status "{{name}}.service" --no-pager -n 15 >&2 || true
            exit 1
        fi
        echo "Deployed and restarted {{name}}.service ($health_url)"
    else
        echo "⚠ systemctl not found — skipped user service registration." >&2
    fi

# Live-reload dev server against fictional .dev-store/ (auto-initializes & seeds if missing).
# Usage: just dev [port | host:port | host port]
dev host="0.0.0.0" port="":
    #!/usr/bin/env bash
    set -euo pipefail
    h="{{host}}"
    p="{{port}}"
    if [ -z "$p" ]; then
        if [[ "$h" =~ ^[0-9]+$ ]]; then
            bind="0.0.0.0:$h"
        elif [[ "$h" == *:* ]]; then
            bind="$h"
        else
            bind="$h:8312"
        fi
    else
        bind="$h:$p"
    fi
    if [ ! -f .dev-store/config.yaml ] || [ ! -d .dev-store/store ]; then
        go run ./cmd/flapboard seed-demo --config .dev-store/config.yaml --init-if-missing
    fi
    exec air -c .air.toml -- --bind "$bind"

# Wipe and re-seed the fictional .dev-store/ demo dataset cleanly.
dev-reset:
    rm -rf .dev-store
    go run ./cmd/flapboard seed-demo --config .dev-store/config.yaml --init-if-missing

# Read-only dev preview against your real store (auto-detects /ctx/flapboard-store in jail or host config/XDG store).
# Usage: just dev-ro [port | host:port | host port [store]]
dev-ro host="" port="" store="":
    #!/usr/bin/env bash
    set -euo pipefail
    h="{{host}}"
    p="{{port}}"
    s="{{store}}"
    if [ -n "$h" ] && [ -d "$h" ]; then
        s="$h"
        h="${p:-}"
        p=""
    fi
    if [ -z "$h" ]; then
        if [ -n "${YOLO_VERSION:-}" ]; then
            bind="0.0.0.0:8312"
        else
            bind="127.0.0.1:8312"
        fi
    elif [ -z "$p" ]; then
        if [[ "$h" =~ ^[0-9]+$ ]]; then
            bind="127.0.0.1:$h"
        elif [[ "$h" == *:* ]]; then
            bind="$h"
        else
            bind="$h:8312"
        fi
    else
        bind="$h:$p"
    fi
    if [ -z "$s" ]; then
        if [ -d "/ctx/flapboard-store" ]; then
            s="/ctx/flapboard-store"
        else
            cfg_file="${XDG_CONFIG_HOME:-$HOME/.config}/flapboard/config.yaml"
            if [ -f "$cfg_file" ]; then
                s="$(awk -F': ' '/^store_dir:/ {print $2; exit}' "$cfg_file" 2>/dev/null | tr -d '"' | tr -d "'" | xargs || true)"
                s="${s/#\~/$HOME}"
            fi
            s="${s:-${XDG_DATA_HOME:-$HOME/.local/share}/flapboard/store}"
        fi
    fi
    rm -f .flapboard-dev/ro.db .flapboard-dev/ro.db-shm .flapboard-dev/ro.db-wal
    exec go run ./cmd/flapboard serve --dev --read-only --init-if-missing \
        --config .flapboard-dev/ro-config.yaml \
        --store-dir "$s" \
        --db-path .flapboard-dev/ro.db \
        --bind "$bind" \
        --verbose

check: format lint test

check-ci: lint-ci test

check-fast: lint-ci
    go test -short -race ./...

format:
    go fmt ./...

lint:
    go vet ./...
    staticcheck ./...

lint-ci:
    test -z "$(gofmt -l .)" || (gofmt -l . && exit 1)
    go vet ./...
    staticcheck ./...

test *args:
    go test -race ./... {{args}}

done: check-ci
    git status --short

last-release:
    @git tag -l 'v*' --sort=-v:refname | head -n 1

release version:
    #!/usr/bin/env bash
    set -euo pipefail
    tag="v{{version}}"
    just check-ci
    if [ -n "$(git status --porcelain)" ]; then
        echo "Working tree is not clean; commit or stash changes first." >&2
        exit 1
    fi
    git tag -a "$tag" -m "Release $tag"
    git push origin "$tag"
    echo "Tagged and pushed $tag"

# Opt-in scale spot-check (tier: 10k, 100k, or 1m); see docs/design/scale-spot-check-harness.md.
scale-check tier="10k":
    FLAPBOARD_SCALE={{tier}} go test -v -count=1 -timeout 30m ./internal/server -run TestScaleSpotCheck

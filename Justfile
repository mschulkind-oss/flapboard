default:
    @just --list

setup:
    go mod download

build:
    go build -o flapboard ./cmd/flapboard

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
    go build -o "$gobin/{{name}}" ./cmd/flapboard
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
        echo "Deployed and restarted {{name}}.service"
    else
        echo "⚠ systemctl not found — skipped user service registration." >&2
    fi

dev:
    air -c .air.toml

# Read-only dev preview against a mounted real store (e.g. /ctx/flapboard-store) on 0.0.0.0:8312.
dev-ro store="/ctx/flapboard-store" bind="0.0.0.0:8312":
    rm -f .flapboard-dev/ro.db .flapboard-dev/ro.db-shm .flapboard-dev/ro.db-wal
    go run ./cmd/flapboard serve --dev --read-only --init-if-missing \
        --config .flapboard-dev/ro-config.yaml \
        --store-dir "{{store}}" \
        --db-path .flapboard-dev/ro.db \
        --bind "{{bind}}" \
        --verbose

check: format lint test

check-ci: lint-ci test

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

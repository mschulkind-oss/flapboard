default:
    @just --list

setup:
    go mod download
    npm ci

# Build frontend/dist with Vite, then mirror it into web/dist (the embed target).
# Keeps the tracked web/dist/.gitkeep. Without npm it warns and keeps any existing bundle.
web-sync:
    #!/usr/bin/env bash
    set -euo pipefail
    if ! command -v npm >/dev/null 2>&1; then
        echo "⚠ npm not found — skipped web bundle build; keeping existing web/dist (run 'just setup' and 'just web-sync' on a host with npm)." >&2
        exit 0
    fi
    npm run build -w frontend
    mkdir -p web/dist
    for f in web/dist/* web/dist/.[!.]*; do
        [ -e "$f" ] || continue
        [ "${f##*/}" = .gitkeep ] || rm -rf "$f"
    done
    cp -R frontend/dist/. web/dist/

# Build the web bundle only when web/dist/index.html is missing (never rebuilds an existing bundle).
web-ensure:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ ! -f web/dist/index.html ]; then
        {{just_executable()}} web-sync
    fi

# Refresh the web bundle, then build ./flapboard.
build: web-sync build-bin

# Build ./flapboard after ensuring the web bundle exists (reuses an existing bundle).
build-bin: web-ensure
    #!/usr/bin/env bash
    set -euo pipefail
    pkg="github.com/mschulkind-oss/flapboard/internal/buildinfo"
    ver="${FLAPBOARD_BUILD_VERSION:-$(git describe --tags --exact-match 2>/dev/null || echo dev)}"
    sha="${FLAPBOARD_BUILD_COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo unknown)}"
    dirty="false"
    if [ -n "$(git status --porcelain 2>/dev/null || true)" ]; then dirty="true"; fi
    btime="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    go build -trimpath \
        -ldflags "-X ${pkg}.version=${ver} -X ${pkg}.commit=${sha} -X ${pkg}.dirty=${dirty} -X ${pkg}.buildTime=${btime}" \
        -o flapboard ./cmd/flapboard

# Build ./flapboard-bridge with -tags bridge_only (the bridge-only binary).
build-bridge: web-ensure
    go build -trimpath -tags bridge_only -o flapboard-bridge ./cmd/flapboard

# Storybook workbench (frontend/.storybook lands in fe-2).
storybook:
    #!/usr/bin/env bash
    set -euo pipefail
    if ! node -e 'process.exit(require("./frontend/package.json").scripts?.storybook ? 0 : 1)'; then
        echo "✗ no 'storybook' script in frontend/package.json yet — Storybook is added by fe-2." >&2
        exit 1
    fi
    npm run storybook -w frontend

storybook-build:
    #!/usr/bin/env bash
    set -euo pipefail
    if ! node -e 'process.exit(require("./frontend/package.json").scripts?.["build-storybook"] ? 0 : 1)'; then
        echo "✗ no 'build-storybook' script in frontend/package.json yet — Storybook is added by fe-2." >&2
        exit 1
    fi
    if [ ! -x node_modules/.bin/storybook ]; then npm ci; fi
    npm run build-storybook -w frontend

# Install the host binary into $GOBIN/<name> (default flapboard; falls back to $GOPATH/bin).
# Host-only: refuses inside a yolo-jail so an in-jail build never shadows the host/pack binary.
install name="flapboard": web-sync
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
    pkg="github.com/mschulkind-oss/flapboard/internal/buildinfo"
    ver="${FLAPBOARD_BUILD_VERSION:-$(git describe --tags --exact-match 2>/dev/null || echo dev)}"
    sha="${FLAPBOARD_BUILD_COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo unknown)}"
    dirty="false"
    if [ -n "$(git status --porcelain 2>/dev/null || true)" ]; then dirty="true"; fi
    btime="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    go build -trimpath \
        -ldflags "-X ${pkg}.version=${ver} -X ${pkg}.commit=${sha} -X ${pkg}.dirty=${dirty} -X ${pkg}.buildTime=${btime}" \
        -o "$gobin/{{name}}" ./cmd/flapboard
    echo "Installed $gobin/{{name}} (${ver} ${sha}${dirty:+ dirty=${dirty}})"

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
        expected_sha="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
        live_sha=""
        if command -v jq >/dev/null 2>&1; then
            live_sha="$(printf '%s' "$last_health" | jq -r '.commit // empty' 2>/dev/null || true)"
            live_ver="$(printf '%s' "$last_health" | jq -r '.version // "dev"' 2>/dev/null || true)"
            live_time="$(printf '%s' "$last_health" | jq -r '.build_time // ""' 2>/dev/null || true)"
            live_bundle="$(printf '%s' "$last_health" | jq -r '.web_bundle // ""' 2>/dev/null || true)"
        else
            live_sha="$(printf '%s' "$last_health" | sed -n 's/.*"commit"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
            live_ver="$(printf '%s' "$last_health" | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
            live_time="$(printf '%s' "$last_health" | sed -n 's/.*"build_time"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
            live_bundle="$(printf '%s' "$last_health" | sed -n 's/.*"web_bundle"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
        fi
        echo "Live /v1/health: version=${live_ver:-dev} commit=${live_sha:-missing} build_time=${live_time:-unknown} web_bundle=${live_bundle:-none}"
        if [ "$expected_sha" != "unknown" ] && [ "$live_sha" != "$expected_sha" ]; then
            echo "✗ {{name}}.service commit mismatch: live=${live_sha:-missing} expected=${expected_sha}" >&2
            exit 1
        fi
        echo "Deployed and restarted {{name}}.service ($health_url)"
    else
        echo "⚠ systemctl not found — skipped user service registration." >&2
    fi

# Live-reload dev loop (overmind: Go backend via air + Vite HMR) against fictional .dev-store/ (auto-seeds if missing).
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
            bind="$h:${PORT:-8312}"
        fi
    else
        bind="$h:$p"
    fi
    if [ ! -f .dev-store/config.yaml ] || [ ! -d .dev-store/store ]; then
        go run ./cmd/flapboard seed-demo --config .dev-store/config.yaml --init-if-missing
    fi
    # Overmind runs the Go backend (air, live reload) and Vite (HMR) from the Procfile.
    export PORT="${bind##*:}"
    export FLAPBOARD_FRONTEND_HOST="${bind%:*}"
    export FLAPBOARD_BIND="${FLAPBOARD_BIND:-127.0.0.1:8313}"
    export FLAPBOARD_BACKEND="${FLAPBOARD_BACKEND:-http://$FLAPBOARD_BIND}"
    # --no-port: Overmind must not rewrite PORT per process; Vite gets the forwarded $PORT as-is.
    exec overmind start --no-port

# Wipe and re-seed the fictional .dev-store/ demo dataset cleanly.
dev-reset:
    rm -rf .dev-store
    go run ./cmd/flapboard seed-demo --config .dev-store/config.yaml --init-if-missing

# Read-only dev preview against your real store (auto-detects /ctx/flapboard-store in jail or host config/XDG store).
# Usage: just dev-ro [port | host:port | host port [store]]
dev-ro host="" port="" store="": web-ensure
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
            bind="$h:${PORT:-8312}"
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

check-ci: lint-ci test frontend-check storybook-build script-tests

# Keep every top-level script test in the read-only CI gate.
script-tests:
    node --test scripts/*.test.mjs

# Frontend gate: format, lint, typecheck, Vitest, and the production build.
# Installs workspace dependencies first when a clean checkout has none.
frontend-check:
    @if [ ! -x node_modules/.bin/prettier ]; then npm ci; fi
    npm run check -w frontend

# Real-browser Playwright checks (frontend/e2e). Runs only inside the pinned Playwright image, locally and in CI.
# Pass --update-snapshots to write new visual baselines.
# FLAPBOARD_VISUAL_REVIEW_ONLY=1 is forwarded into the container only when set to 1 (visual review capture mode).
e2e *args: web-sync
    #!/usr/bin/env bash
    set -euo pipefail
    if [ ! -x node_modules/.bin/playwright ]; then npm ci; fi
    pkg="github.com/mschulkind-oss/flapboard/internal/buildinfo"
    ver="${FLAPBOARD_BUILD_VERSION:-$(git describe --tags --exact-match 2>/dev/null || echo dev)}"
    sha="${FLAPBOARD_BUILD_COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo unknown)}"
    dirty="false"
    if [ -n "$(git status --porcelain 2>/dev/null || true)" ]; then dirty="true"; fi
    btime="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    CGO_ENABLED=0 go build -trimpath \
        -ldflags "-X ${pkg}.version=${ver} -X ${pkg}.commit=${sha} -X ${pkg}.dirty=${dirty} -X ${pkg}.buildTime=${btime}" \
        -o flapboard ./cmd/flapboard
    ver="$(node -p 'require("./node_modules/@playwright/test/package.json").version')"
    userns_flags=()
    if [ "$(id -u)" -ne 0 ]; then
        userns_flags=(--userns=keep-id)
    fi
    review_env=()
    if [ "${FLAPBOARD_VISUAL_REVIEW_ONLY:-}" = "1" ]; then
        review_env=(-e FLAPBOARD_VISUAL_REVIEW_ONLY=1)
    fi
    podman run --rm --ipc=host "${userns_flags[@]}" --user "$(id -u):$(id -g)" -e HOME=/tmp "${review_env[@]}" -v "$PWD:/repo" -w /repo/frontend \
        "mcr.microsoft.com/playwright:v${ver}-noble" /repo/node_modules/.bin/playwright test {{args}}

# Capture visual-baseline candidates (review-only, no snapshot writes) and build the owner review gallery
# under tmp/visual-review/ (index.html, review-manifest.json). Never touches committed baselines.
visual-review: web-sync
    #!/usr/bin/env bash
    set -euo pipefail
    FLAPBOARD_VISUAL_REVIEW_ONLY=1 just e2e e2e/visual-baselines.spec.ts
    node scripts/visual-review-triptych.mjs \
        --candidates frontend/test-results/candidates \
        --snapshot-paths frontend/test-results/snapshot-paths \
        --lock frontend/e2e/visual-baselines.lock.json \
        --manifest docs/audits/web-ui-parity-reference/manifest.json \
        --out tmp/visual-review

# Install owner-reviewed candidates as committed baselines. Fails closed unless every reviewed PNG matches
# tmp/visual-review/review-manifest.json and HEAD. Owner records sign-off in visual-baselines.lock.json afterwards.
e2e-lock-baselines:
    node scripts/visual-review-triptych.mjs --lock-baselines \
        --review-manifest tmp/visual-review/review-manifest.json \
        --lock frontend/e2e/visual-baselines.lock.json

check-fast: lint-ci
    go test -short -race ./...

format:
    go fmt ./...

lint:
    go vet ./...
    staticcheck ./...

lint-ci:
    #!/usr/bin/env bash
    set -euo pipefail
    mapfile -t go_files < <(git ls-files --cached --others --exclude-standard -- '*.go')
    if [ "${#go_files[@]}" -gt 0 ]; then
        unformatted="$(gofmt -l "${go_files[@]}")"
        if [ -n "$unformatted" ]; then
            echo "$unformatted"
            exit 1
        fi
    fi
    go vet ./...
    staticcheck ./...
    statemap check docs/design/external-lifecycle.sm
    statemap gen --go --check --out internal/lifecycle/lifecycle.go docs/design/external-lifecycle.sm
    sh scripts/test-changelog-section.sh
    sh scripts/release-tag-matches_test.sh
    sh scripts/verify-bridge-only_test.sh
    sh scripts/testing-floor-recipes_test.sh

test *args:
    go test -race ./... {{args}}

# Go statement coverage over ./...; fails when the total is below threshold (not part of check-ci or CI).
coverage threshold="70":
    #!/usr/bin/env bash
    set -euo pipefail
    go test -race -covermode=atomic -coverprofile=coverage.out ./...
    total="$(go tool cover -func=coverage.out | awk '/^total:/ {print $3}')"
    num="${total%\%}"
    if ! printf '%s\n' "$num" | grep -Eq '^[0-9]+(\.[0-9]+)?$'; then
        echo "coverage: no parseable 'total:' line in go tool cover -func=coverage.out (got '${total}'); failing closed" >&2
        exit 1
    fi
    echo "total statement coverage: ${total} (threshold: {{threshold}}%)"
    if ! awk -v t="$num" -v th="{{threshold}}" 'BEGIN { exit !(t+0 >= th+0) }'; then
        echo "coverage: ${total} is below the {{threshold}}% threshold" >&2
        exit 1
    fi

fuzz time="5s":
    go test -run=^$ -fuzz=^FuzzParseTicketID$ -fuzztime={{time}} ./internal/model
    go test -run=^$ -fuzz=^FuzzNormalizeAndValidateTopic$ -fuzztime={{time}} ./internal/model
    go test -run=^$ -fuzz=^FuzzSplitFrontmatter$ -fuzztime={{time}} ./internal/store
    go test -run=^$ -fuzz=^FuzzTicketMarkdownRoundTrip$ -fuzztime={{time}} ./internal/store
    go test -run=^$ -fuzz=^FuzzFormatFTS5Query$ -fuzztime={{time}} ./internal/index
    go test -run=^$ -fuzz=^FuzzHumanSessionCookie$ -fuzztime={{time}} ./internal/server
    go test -run=^$ -fuzz=^FuzzParseListFilterAndSince$ -fuzztime={{time}} ./internal/server
    go test -run=^$ -fuzz=^FuzzParseGitHubOutputs$ -fuzztime={{time}} ./internal/sync/github
    go test -run=^$ -fuzz=^FuzzPolicyEvaluate$ -fuzztime={{time}} ./internal/policy

# Report-only Go mutation testing (go-mutesting, pinned; run via go run, go.mod unchanged).
# Prints the mutation score and survivors; fails only when the tool itself fails.
# Not part of check-ci, the landing gate or CI. Default packages: model, policy, lifecycle.
mutate *pkgs:
    #!/usr/bin/env bash
    set -euo pipefail
    targets="{{pkgs}}"
    if [ -z "$targets" ]; then targets="./internal/model/... ./internal/policy/... ./internal/lifecycle/..."; fi
    go run github.com/avito-tech/go-mutesting/cmd/go-mutesting@v0.0.0-20251224154403-466f39c6965a $targets

done: check-ci
    git status --short

# Fail-closed writer gate: every admitted ticket.md writer must be bridge-or-newer before a feature release.
# See docs/reference/release-rollback-unknown-frontmatter.md. Bare run is the feature floor check.
writer-gate *args:
    go run ./tools/writer-gate -feature {{args}}

# Request a release of CHANGELOG.md's newest dated section, for this exact commit.
# Takes no version argument: renames [Unreleased] -> [X.Y.Z] - YYYY-MM-DD in CHANGELOG.md,
# commits, pushes to main, and runs `just release`. See docs/reference/release-process.md.
release *args:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -n {{ quote(args) }} ]; then
        if v="$(sh scripts/release-version.sh 2>/dev/null)"; then
            echo "✗ 'just release' takes no version; it releases $v from CHANGELOG.md — run 'just release' with no argument." >&2
        else
            echo "✗ 'just release' takes no version; it reads it from CHANGELOG.md's newest dated section — run 'just release' with no argument." >&2
        fi
        exit 2
    fi
    if ! v="$(sh scripts/release-version.sh)"; then
        echo "  No release request was sent." >&2
        exit 1
    fi
    echo "Releasing v$v, CHANGELOG.md's newest dated section."
    if [ -n "$(git status --porcelain)" ]; then
        echo "✗ the working tree is dirty — commit or stash first. No release request was sent." >&2
        git status --short >&2
        exit 1
    fi
    sha="$(git rev-parse HEAD)"
    if ! git fetch --quiet --prune origin main; then
        echo "✗ could not refresh origin/main — restore connectivity and retry. No release request was sent." >&2
        exit 1
    fi
    if ! git merge-base --is-ancestor "$sha" FETCH_HEAD; then
        echo "✗ HEAD ($sha) is not contained in origin/main — push/merge this exact commit first." >&2
        echo "  No release request was sent and no newer main commit will be substituted." >&2
        exit 1
    fi
    if ! refs="$(git ls-remote origin "refs/tags/v$v" "refs/tags/v$v^{}")"; then
        echo "✗ could not ask origin whether v$v is already tagged — restore connectivity and retry. No release request was sent." >&2
        exit 1
    fi
    if [ -n "$refs" ]; then
        # Read-only: the tag lands only in FETCH_HEAD, never in refs/tags.
        if ! git fetch --quiet --no-tags origin "refs/tags/v$v"; then
            echo "✗ could not fetch origin's v$v tag to check it — restore connectivity and retry. No release request was sent." >&2
            exit 1
        fi
        tagged="$(git rev-parse --verify --quiet 'FETCH_HEAD^{commit}' || true)"
        if sh scripts/release-tag-matches.sh FETCH_HEAD "$sha" 2>/dev/null; then
            echo "v$v is already tagged at HEAD or its tag-only bundle commit ($tagged); requesting it again, which only a tag-only release can resume (docs/reference/release-process.md)."
        elif [ "$(sh scripts/release-version.sh --unreleased)" = content ]; then
            echo "✗ v$v, CHANGELOG.md's newest dated section, is already tagged at $tagged, and [Unreleased] holds the changes since — rename '## [Unreleased]' to '## [X.Y.Z] - $(date -u +%Y-%m-%d)' for the next version, commit, and run 'just release' again. No release request was sent." >&2
            exit 1
        else
            echo "✗ v$v, CHANGELOG.md's newest dated section, is already tagged at $tagged, and nothing is under [Unreleased] — there is nothing new to release. No release request was sent." >&2
            exit 1
        fi
    fi
    if ! sh scripts/changelog-section.sh "$v" >/dev/null; then
        echo "✗ CHANGELOG.md has no usable section for $v — write and commit it, then retry. No release request was sent." >&2
        exit 1
    fi
    repo="$(sh scripts/github-repo-of.sh)"
    if ! gh workflow run release-request.yml ${repo:+--repo "$repo"} --ref main -f "version=$v" -f "sha=$sha"; then
        echo "✗ could not submit the release request — check gh authentication and Actions permissions, then retry. No tag was created by this command." >&2
        exit 1
    fi
    echo "Release request submitted for v$v at $sha."
    echo "Inspect Actions: gh run list ${repo:+--repo "$repo" }--workflow release-request.yml --limit 5"

# Opt-in scale spot-check (tier: 10k, 100k, or 1m); see docs/reference/scale-spot-check-harness.md.
scale-check tier="10k":
    FLAPBOARD_SCALE={{tier}} go test -v -count=1 -timeout 30m ./internal/server -run TestScaleSpotCheck

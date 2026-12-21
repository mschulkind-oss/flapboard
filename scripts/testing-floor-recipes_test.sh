#!/bin/sh
# Regression tests for the `coverage`, `mutate`, and `e2e` recipes in the real Justfile.
# Run by `just lint-ci` (and so by `just check-ci`).
#
# Every case copies the real Justfile into a throwaway directory, puts stubbed go, npm,
# node, and podman binaries first on PATH, and runs the real `just` recipe. The stubs
# record their argv in a log and return scripted results, so the cases need no network
# and never run a whole-module `go test ./...`.

set -eu

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH='' cd -- "$here/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

pass=0
fail=0

ok() {
    pass=$((pass + 1))
}
bad() {
    echo "FAIL: $1" >&2
    fail=$((fail + 1))
}

if ! command -v just >/dev/null 2>&1; then
    echo "FAIL: just is not on PATH; the recipe regression cases need it." >&2
    exit 1
fi

# --- stubs -----------------------------------------------------------------

mkdir -p "$tmp/bin"
cat >"$tmp/bin/go" <<'EOF'
#!/bin/sh
printf 'go %s [CGO_ENABLED=%s]\n' "$*" "${CGO_ENABLED:-unset}" >>"$STUB_LOG"
case "$1" in
tool)
    printf 'example.test/pkg/file.go:10:\tFunc\t100.0%%\n'
    if [ -n "${STUB_TOTAL:-}" ]; then
        printf 'total:\t(statements)\t%s\n' "$STUB_TOTAL"
    fi
    ;;
run)
    exit "${STUB_MUTATE_RC:-0}"
    ;;
esac
exit 0
EOF
cat >"$tmp/bin/npm" <<'EOF'
#!/bin/sh
printf 'npm %s\n' "$*" >>"$STUB_LOG"
if [ "$1" = ci ]; then
    mkdir -p node_modules/.bin
    printf '#!/bin/sh\nexit 0\n' >node_modules/.bin/playwright
    chmod +x node_modules/.bin/playwright
fi
exit 0
EOF
cat >"$tmp/bin/node" <<'EOF'
#!/bin/sh
printf 'node %s\n' "$*" >>"$STUB_LOG"
echo "1.2.3"
exit 0
EOF
cat >"$tmp/bin/podman" <<'EOF'
#!/bin/sh
printf 'podman %s\n' "$*" >>"$STUB_LOG"
exit 0
EOF
chmod +x "$tmp/bin/go" "$tmp/bin/npm" "$tmp/bin/node" "$tmp/bin/podman"

# new_repo: a fresh directory holding the real Justfile, a frontend/dist bundle for
# web-sync to mirror, and no node_modules/ (so `just e2e` must bootstrap Playwright).
new_repo() {
    rm -rf "$tmp/repo" "$tmp/log"
    mkdir -p "$tmp/repo/frontend/dist" "$tmp/repo/web/dist"
    cp "$root/Justfile" "$tmp/repo/Justfile"
    echo "<!doctype html>" >"$tmp/repo/frontend/dist/index.html"
    : >"$tmp/repo/web/dist/.gitkeep"
    : >"$tmp/log"
}

# run_just <label-args...>: run `just` in the throwaway repo with the stubs first on PATH.
# Sets rc and leaves stdout/stderr in $tmp/out and $tmp/err.
run_just() {
    rc=0
    (cd "$tmp/repo" && STUB_LOG="$tmp/log" PATH="$tmp/bin:$PATH" just "$@") \
        >"$tmp/out" 2>"$tmp/err" || rc=$?
}

# logged <substring>: the stub log contains a line with this substring.
logged() {
    grep -Fq -- "$1" "$tmp/log"
}

# expect_rc <want-zero|want-nonzero> <label>
expect_rc() {
    case "$1" in
    want-zero)
        if [ "$rc" = 0 ]; then ok; else bad "$2: exit $rc, want 0 (stderr: $(cat "$tmp/err"))"; fi
        ;;
    want-nonzero)
        if [ "$rc" != 0 ]; then ok; else bad "$2: exit 0, want non-zero (stdout: $(cat "$tmp/out"))"; fi
        ;;
    esac
}

# expect_logged <substring> <label>
expect_logged() {
    if logged "$1"; then ok; else bad "$2: stub log lacks '$1'; log: $(cat "$tmp/log")"; fi
}

# --- just coverage ---------------------------------------------------------

COVERAGE_CMD="go test -race -covermode=atomic -coverprofile=coverage.out ./..."

new_repo
STUB_TOTAL=72.5% run_just coverage
expect_rc want-zero "coverage default threshold, 72.5%"
expect_logged "$COVERAGE_CMD" "coverage runs race/atomic coverprofile over ./..."
if grep -Fq "total statement coverage: 72.5% (threshold: 70%)" "$tmp/out"; then
    ok
else
    bad "coverage report line missing; stdout: $(cat "$tmp/out")"
fi

new_repo
STUB_TOTAL=69.9% run_just coverage
expect_rc want-nonzero "coverage default threshold, 69.9% just below"

new_repo
STUB_TOTAL=70.0% run_just coverage
expect_rc want-zero "coverage default threshold, exact boundary 70.0%"

new_repo
STUB_TOTAL=0.0% run_just coverage 0
expect_rc want-zero "coverage 0, 0.0%"

new_repo
STUB_TOTAL=72.5% run_just coverage 85
expect_rc want-nonzero "coverage 85, 72.5%"

new_repo
STUB_TOTAL= run_just coverage 0
expect_rc want-nonzero "coverage 0 with no total line fails closed"
if grep -Fq "total" "$tmp/err"; then ok; else bad "missing-total failure lacks a stderr message: $(cat "$tmp/err")"; fi

new_repo
STUB_TOTAL=abc% run_just coverage 0
expect_rc want-nonzero "coverage 0 with unparseable total fails closed"

# --- just mutate -----------------------------------------------------------

MUTATE_PKG=github.com/avito-tech/go-mutesting/cmd/go-mutesting@v0.0.0-20251224154403-466f39c6965a

new_repo
run_just mutate
expect_rc want-zero "mutate default targets"
expect_logged "run $MUTATE_PKG ./internal/model/... ./internal/policy/... ./internal/lifecycle/..." "mutate default targets are forwarded"

new_repo
run_just mutate ./internal/store/...
expect_rc want-zero "mutate caller-supplied package"
expect_logged "run $MUTATE_PKG ./internal/store/..." "mutate forwards a caller-supplied package"
if logged "internal/model/"; then bad "mutate caller override still ran the default targets"; else ok; fi

new_repo
STUB_MUTATE_RC=3 run_just mutate
expect_rc want-nonzero "mutate propagates a go-mutesting failure"

# --- just e2e --------------------------------------------------------------

new_repo
run_just e2e
expect_rc want-zero "e2e with missing playwright"
expect_logged "npm ci" "e2e installs missing playwright via npm ci"
expect_logged "go build -trimpath -ldflags" "e2e builds ./flapboard with build stamp"
expect_logged "flapboard ./cmd/flapboard [CGO_ENABLED=0]" "e2e builds ./flapboard with CGO_ENABLED=0"
expect_logged "podman run" "e2e invokes podman"
expect_logged "mcr.microsoft.com/playwright:v1.2.3-noble" "e2e pins the Playwright image to the package version"
expect_logged "/repo/node_modules/.bin/playwright test" "e2e runs playwright test in the container"

new_repo
mkdir -p "$tmp/repo/node_modules/.bin"
printf '#!/bin/sh\nexit 0\n' >"$tmp/repo/node_modules/.bin/playwright"
chmod +x "$tmp/repo/node_modules/.bin/playwright"
run_just e2e
expect_rc want-zero "e2e with playwright already installed"
if logged "npm ci"; then bad "e2e reinstalled playwright although node_modules/.bin/playwright exists"; else ok; fi

new_repo
run_just e2e --update-snapshots
expect_rc want-zero "e2e forwards --update-snapshots"
expect_logged "playwright test --update-snapshots" "e2e forwards extra args to playwright test"

new_repo
export FLAPBOARD_VISUAL_REVIEW_ONLY=1
run_just e2e
unset FLAPBOARD_VISUAL_REVIEW_ONLY
expect_rc want-zero "e2e in visual review mode"
expect_logged "HOME=/tmp -e FLAPBOARD_VISUAL_REVIEW_ONLY=1 -v" "e2e forwards FLAPBOARD_VISUAL_REVIEW_ONLY=1 into the container"

new_repo
run_just e2e
expect_rc want-zero "e2e without visual review mode"
if logged "FLAPBOARD_VISUAL_REVIEW_ONLY"; then bad "e2e forwarded FLAPBOARD_VISUAL_REVIEW_ONLY although it is unset"; else ok; fi

new_repo
run_just e2e-lock-baselines
expect_rc want-zero "e2e-lock-baselines runs the lock installer"
expect_logged "node scripts/visual-review-triptych.mjs --lock-baselines --review-manifest tmp/visual-review/review-manifest.json" "e2e-lock-baselines invokes --lock-baselines with the review manifest"

new_repo
run_just visual-review
expect_rc want-zero "visual-review captures candidates and builds the gallery"
expect_logged "HOME=/tmp -e FLAPBOARD_VISUAL_REVIEW_ONLY=1 -v" "visual-review sets review-only capture mode in the container"
expect_logged "playwright test e2e/visual-baselines.spec.ts" "visual-review runs the visual baselines spec"
expect_logged "node scripts/visual-review-triptych.mjs --candidates frontend/test-results/candidates" "visual-review builds the gallery from candidates"

if [ "$fail" -ne 0 ]; then
    echo "testing-floor-recipes: $fail failed, $pass passed" >&2
    exit 1
fi
echo "testing-floor-recipes: $pass passed"

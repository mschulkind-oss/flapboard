#!/bin/sh
# Regression tests for scripts/verify-bridge-only.sh. Run by `just lint-ci` (and so `just check-ci`).
#
# Each case builds a throwaway repository holding the script and its revision list. The key
# case: a feature-bearing commit (exposing all_events) must be refused by bridge_only even when
# its SHA is listed, so a feature-bearing tag cannot publish through the bridge path.

set -eu

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH='' cd -- "$here/.." && pwd)
script="$root/scripts/verify-bridge-only.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

pass=0
fail=0
ok() {
    pass=$((pass + 1))
}
bad() {
    echo "FAIL: $1" >&2
    fail=$((fail + 1))
}

repo="$tmp/repo"
git init -q "$repo"
mkdir -p "$repo/internal/server" "$repo/scripts" "$repo/config/release"
cp "$script" "$repo/scripts/verify-bridge-only.sh"
printf 'package server\n\nfunc Bridge() {}\n' > "$repo/internal/server/server.go"
git -C "$repo" add -A
git -C "$repo" commit -qm bridge
bridge=$(git -C "$repo" rev-parse HEAD)

printf 'package server\n\nfunc Watch(q string) bool { return q == "all_events" }\n' > "$repo/internal/server/server.go"
git -C "$repo" commit -qam feature
feature=$(git -C "$repo" rev-parse HEAD)

list="$repo/config/release/bridge-only-revisions.txt"
run_check() {
    (cd "$repo" && sh scripts/verify-bridge-only.sh "$1" >/dev/null 2>&1)
}
expect() {
    want=$1
    sha=$2
    name=$3
    if run_check "$sha"; then got=0; else got=$?; fi
    if [ "$want" = pass ] && [ "$got" -eq 0 ]; then ok; return; fi
    if [ "$want" = refuse ] && [ "$got" -ne 0 ] && [ "$got" -ne 2 ]; then ok; return; fi
    bad "$name (exit $got)"
}

# Empty list: nothing is verified, so every revision is refused.
: > "$list"
expect refuse "$bridge" "empty list refuses bridge revision"

# Listed bridge revision with no exposure passes.
printf '%s\n' "$bridge" > "$list"
expect pass "$bridge" "listed clean revision passes"

# Unlisted SHA is refused even if its tree is clean.
expect refuse "$feature" "unlisted feature-bearing revision refused"

# A feature-bearing revision cannot publish through bridge_only even when listed.
printf '%s\n' "$bridge" "$feature" > "$list"
expect refuse "$feature" "listed feature-bearing revision refused by exposure scan"
expect pass "$bridge" "listed clean revision still passes beside a feature entry"

# Malformed input is a usage error (exit 2), never a pass.
if (cd "$repo" && sh scripts/verify-bridge-only.sh "not-a-sha" >/dev/null 2>&1); then
    bad "malformed SHA accepted"
else
    ok
fi

echo "verify-bridge-only tests: $pass passed, $fail failed"
[ "$fail" -eq 0 ]

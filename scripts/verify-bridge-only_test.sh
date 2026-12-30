#!/bin/sh
# Regression tests for scripts/verify-bridge-only.sh. Run by `just lint-ci` (and so `just check-ci`).
#
# Each case builds commits in a throwaway repository holding a small Go module, the verifier, and
# its revision list. The key cases: a feature-bearing commit must be refused by bridge_only even when
# its SHA is listed (so a feature-bearing tag cannot publish through the bridge path), including legacy
# commits that leak feature names without -tags bridge_only isolation.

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
mkdir -p "$repo/scripts" "$repo/internal/server" "$repo/internal/model" "$repo/cmd/flapboard"
cp "$script" "$repo/scripts/verify-bridge-only.sh"
printf 'module example.invalid/bridge\n\ngo 1.21\n' > "$repo/go.mod"
cat > "$repo/cmd/flapboard/main.go" <<'EOF'
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Bool("for", false, "watch for a project")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
	}
	fmt.Println("ok")
}
EOF
printf 'package server\n\nfunc Bridge() {}\n' > "$repo/internal/server/server.go"
printf 'package model\n\ntype Ticket struct{ Title string }\n' > "$repo/internal/model/model.go"
git -C "$repo" add -A
git -C "$repo" commit -qm bridge
bridge=$(git -C "$repo" rev-parse HEAD)

# start BASE: check out a fresh branch at BASE with a clean tree; the caller then writes files.
branch_no=0
start() {
    branch_no=$((branch_no + 1))
    git -C "$repo" checkout -q --force -B "case-$branch_no" "$1"
    git -C "$repo" clean -fdq
}
# finish MSG: commit the files written since start and print the new SHA.
finish() {
    git -C "$repo" add -A
    git -C "$repo" commit -qm "$1"
    git -C "$repo" rev-parse HEAD
}

# The revision list lives outside the repository so the clean step between cases never removes it.
list="$tmp/bridge-only-revisions.txt"
run_check() {
    (cd "$repo" && BRIDGE_ONLY_REVISIONS="$list" sh scripts/verify-bridge-only.sh "$1" >/dev/null 2>&1)
}
# expect pass|refuse|usage SHA NAME: pass needs exit 0, refuse exit 1, usage exit 2.
expect() {
    want=$1
    sha=$2
    name=$3
    if run_check "$sha"; then got=0; else got=$?; fi
    case "$want" in
        pass) [ "$got" -eq 0 ] && ok || bad "$name (exit $got, want 0)" ;;
        refuse) [ "$got" -eq 1 ] && ok || bad "$name (exit $got, want 1)" ;;
        usage) [ "$got" -eq 2 ] && ok || bad "$name (exit $got, want 2)" ;;
    esac
}

# Empty list: nothing is verified, so every revision is refused.
: > "$list"
expect refuse "$bridge" "empty list refuses bridge revision"

# Listed clean bridge revision passes.
printf '%s\n' "$bridge" > "$list"
expect pass "$bridge" "listed clean revision passes"

# Feature-bearing revision that is not listed is refused.
start "$bridge"
printf 'package server\n\nconst Watch = "all_events"\n' > "$repo/internal/server/feature.go"
feature_all=$(finish "feature all_events")
expect refuse "$feature_all" "unlisted feature-bearing revision refused"

# Listed, but compiled under -tags bridge_only: all_events leaks.
printf '%s\n' "$bridge" "$feature_all" > "$list"
expect refuse "$feature_all" "listed all_events leak refused"

# Listed: watch_on leaking into a compiled file is refused.
start "$bridge"
printf 'package server\n\nconst Watch = "watch_on"\n' > "$repo/internal/server/watch.go"
watch_on=$(finish "feature watch_on")
printf '%s\n' "$bridge" "$watch_on" > "$list"
expect refuse "$watch_on" "listed watch_on leak refused"

# Listed: unwatch_on leaking into a compiled file is refused.
start "$bridge"
printf 'package server\n\nconst Unwatch = "unwatch_on"\n' > "$repo/internal/server/unwatch.go"
unwatch_on=$(finish "feature unwatch_on")
printf '%s\n' "$bridge" "$unwatch_on" > "$list"
expect refuse "$unwatch_on" "listed unwatch_on leak refused"

# Listed: the model exposing watcher_rules and terminal_changed_at under the bridge build is refused.
start "$bridge"
printf 'package model\n\ntype Ticket struct {\n\tTitle string `yaml:"watcher_rules,omitempty"`\n\tTerm string `yaml:"terminal_changed_at,omitempty"`\n}\n' > "$repo/internal/model/model.go"
model_fields=$(finish "feature model fields")
printf '%s\n' "$bridge" "$model_fields" > "$list"
expect refuse "$model_fields" "listed watcher_rules/terminal_changed_at model refused"

# Listed: a feature flag compiled into the CLI is refused (legacy commit without -tags isolation).
start "$bridge"
printf 'package main\n\nimport "flag"\n\nfunc init() { flag.Bool("all-events", false, "") }\n' > "$repo/cmd/flapboard/all.go"
cli_flag=$(finish "feature cli flag")
printf '%s\n' "$bridge" "$cli_flag" > "$list"
expect refuse "$cli_flag" "listed all-events CLI flag refused"

# Listed: feature names behind !bridge_only with a clean bridge_only file set pass (isolated split).
start "$bridge"
printf '//go:build !bridge_only\n\npackage server\n\nconst Watch = "all_events"\n' > "$repo/internal/server/all_default.go"
printf '//go:build bridge_only\n\npackage server\n\nconst Bridge = true\n' > "$repo/internal/server/all_bridge.go"
isolated=$(finish "isolated feature split")
printf '%s\n' "$bridge" "$isolated" > "$list"
expect pass "$isolated" "listed revision isolated behind !bridge_only passes"

# Listed: feature names only in test files are not compiled into the bridge build and pass.
start "$bridge"
printf 'package server\n\nconst Watch = "all_events"\n' > "$repo/internal/server/server_test.go"
test_only=$(finish "feature in test only")
printf '%s\n' "$bridge" "$test_only" > "$list"
expect pass "$test_only" "listed revision with feature names only in tests passes"

# An unrelated runtime error must not masquerade as unknown-flag rejection.
start "$bridge"
cat > "$repo/cmd/flapboard/main.go" <<'EOF'
package main
import ("fmt"; "os")
func main() { fmt.Fprintln(os.Stderr, "connection refused"); os.Exit(1) }
EOF
runtime_error=$(finish "runtime failure")
printf '%s\n' "$runtime_error" > "$list"
expect refuse "$runtime_error" "runtime error does not prove flag rejection"

# Listed clean bridge revision still passes beside feature entries.
printf '%s\n' "$feature_all" "$bridge" > "$list"
expect pass "$bridge" "listed clean revision passes beside a feature entry"

# Malformed input is a usage error (exit 2), never a pass.
expect usage "not-a-sha" "malformed SHA is a usage error"

echo "verify-bridge-only tests: $pass passed, $fail failed"
[ "$fail" -eq 0 ]

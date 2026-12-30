#!/bin/sh
# Verify that SHA is a bridge-only revision eligible for a bridge_only release.
#
# Usage: sh scripts/verify-bridge-only.sh FULL_SHA
#
# Refuses (exit 1) unless all of these hold:
#   1. SHA is a full commit listed in config/release/bridge-only-revisions.txt (the list is read
#      from the checkout running this script, the trusted workflow commit, never the release tree);
#      an empty or unlisted list refuses.
#   2. SHA is archived into a temporary directory and `go list -tags bridge_only` over ./internal/...
#      and ./cmd/... yields the exact compiled non-test Go files; none of them may mention
#      watch_on, watch-on, unwatch_on, unwatch-on, all_events, all-events, watcher_rules, or
#      terminal_changed_at.
#   3. The bridge binary, built from that archive with -tags bridge_only, exposes no --watch-on,
#      --unwatch-on, or --all-events in `watch --help` and rejects --all-events.
# Exit 2 on usage errors (malformed SHA). Tested by scripts/verify-bridge-only_test.sh.
set -eu

list="${BRIDGE_ONLY_REVISIONS:-config/release/bridge-only-revisions.txt}"
sha="${1:-}"
pattern='watch_on|watch-on|unwatch_on|unwatch-on|all_events|all-events|watcher_rules|terminal_changed_at'

if ! printf '%s\n' "$sha" | grep -Eq '^[0-9a-f]{40}$'; then
    echo "verify-bridge-only: usage: verify-bridge-only.sh FULL_SHA" >&2
    exit 2
fi
if ! git cat-file -e "$sha^{commit}" 2>/dev/null; then
    echo "verify-bridge-only: $sha is not a commit in this repository." >&2
    exit 1
fi
if [ ! -f "$list" ]; then
    echo "verify-bridge-only: missing $list; refusing bridge_only release." >&2
    exit 1
fi
listed=$(sed -e 's/#.*//' -e 's/[[:space:]]//g' "$list" | grep -Fx "$sha" || true)
if [ -z "$listed" ]; then
    echo "verify-bridge-only: $sha is not a verified bridge-only revision in $list; refusing bridge_only release." >&2
    exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
src="$tmp/src"
mkdir "$src"
git archive --format=tar "$sha" | tar -x -C "$src"

# The compiled non-test file graph under the bridge build tag.
files=$(cd "$src" && go list -tags bridge_only \
    -f '{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}
{{end}}{{range .CgoFiles}}{{$d}}/{{.}}
{{end}}' ./internal/... ./cmd/...) || {
    echo "verify-bridge-only: go list -tags bridge_only failed on $sha; refusing bridge_only release." >&2
    exit 1
}
if [ -z "$files" ]; then
    echo "verify-bridge-only: no compiled Go files for $sha under -tags bridge_only; refusing bridge_only release." >&2
    exit 1
fi
leak=0
while IFS= read -r f; do
    [ -n "$f" ] || continue
    rc=0
    grep -nE "$pattern" "$f" >&2 || rc=$?
    case "$rc" in
        0) leak=1 ;;
        1) ;;
        *)
            echo "verify-bridge-only: grep failed ($rc) on $f." >&2
            exit 1
            ;;
    esac
done <<EOF
$files
EOF
if [ "$leak" -ne 0 ]; then
    echo "verify-bridge-only: $sha compiles feature names under -tags bridge_only; refusing bridge_only release." >&2
    exit 1
fi

# The bridge binary's CLI surface.
bin="$tmp/flapboard-bridge"
if ! (cd "$src" && go build -tags bridge_only -trimpath -o "$bin" ./cmd/flapboard) >&2; then
    echo "verify-bridge-only: go build -tags bridge_only failed on $sha; refusing bridge_only release." >&2
    exit 1
fi
help=$("$bin" watch --help 2>&1 || true)
if printf '%s\n' "$help" | grep -Eq -- '--(watch-on|unwatch-on|all-events)'; then
    echo "verify-bridge-only: bridge binary for $sha exposes a feature flag in watch --help; refusing bridge_only release." >&2
    exit 1
fi
rc=0
diagnostic=$("$bin" watch --all-events 2>&1 </dev/null) || rc=$?
if [ "$rc" -eq 0 ] || ! printf '%s\n' "$diagnostic" | grep -Fxq -- 'flag provided but not defined: -all-events'; then
    echo "verify-bridge-only: bridge binary for $sha did not reject --all-events with the unknown-flag diagnostic; refusing bridge_only release." >&2
    printf '%s\n' "$diagnostic" >&2
    exit 1
fi
echo "verify-bridge-only: $sha is a verified bridge-only revision."

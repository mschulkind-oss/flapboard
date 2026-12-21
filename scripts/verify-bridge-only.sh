#!/bin/sh
# Verify that SHA is a bridge-only revision eligible for a bridge_only release.
#
# Usage: sh scripts/verify-bridge-only.sh SHA
#
# Refuses (exit 1) unless SHA is a full commit listed in config/release/bridge-only-revisions.txt
# AND its tree, read with git grep, exposes none of watch_on, unwatch_on, or all_events in
# non-test Go under internal/ or cmd/. Exit 2 on usage errors. The list is read from the
# checkout running this script (the trusted workflow commit), never from the release tree.
# Run by release.yml when bridge_only is true; tested by scripts/verify-bridge-only_test.sh.
set -eu

list="${BRIDGE_ONLY_REVISIONS:-config/release/bridge-only-revisions.txt}"
sha="${1:-}"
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
status=0
git grep -nE 'watch_on|unwatch_on|all_events|all-events' "$sha" -- 'internal' 'cmd' ':!*_test.go' >&2 || status=$?
case "$status" in
    0)
        echo "verify-bridge-only: $sha exposes watch_on, unwatch_on, or all_events; refusing bridge_only release." >&2
        exit 1
        ;;
    1) ;;
    *)
        echo "verify-bridge-only: git grep failed ($status) on $sha." >&2
        exit 1
        ;;
esac
echo "verify-bridge-only: $sha is a verified bridge-only revision."

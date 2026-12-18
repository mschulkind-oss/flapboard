#!/bin/sh
# Decide whether a release tag is a valid tag for the proven commit S.
#
# Usage:
#   release-tag-matches.sh <tag-or-ref> <sha>
#
# Release tags carry the built web bundle (design docs/design/vite-react-storybook-web-ui.md
# §2.5, D-FE5): release-request.yml mints a tag-only commit T whose tree is S's tree plus
# web/dist/, and tags T instead of S. Every "does the tag match the requested SHA" check
# (`just release`'s preflight, release-request.yml, release.yml, publish.yml) shares this
# predicate, so the shape rule lives in one place.
#
# It passes (exit 0) when the commit the ref resolves to, T:
#   - has exactly one parent, that parent is S, and its diff over S is non-empty and
#     confined to web/dist/ (a tag-only bundle commit); or
#   - equals S (a tag created before tags carried the bundle; only for resuming one).
# It refuses (exit 1, with the reason on stderr) everything else, including a ref or SHA
# that does not resolve to a commit. Exit 2 is a usage error.
set -eu

if [ "$#" -ne 2 ] || [ -z "$1" ] || [ -z "$2" ]; then
    echo "usage: release-tag-matches.sh <tag-or-ref> <sha>" >&2
    exit 2
fi
ref=$1
want=$2

if ! t=$(git rev-parse --verify --quiet "${ref}^{commit}"); then
    echo "✗ ${ref} does not resolve to a commit in this repository." >&2
    exit 1
fi
if ! s=$(git rev-parse --verify --quiet "${want}^{commit}"); then
    echo "✗ ${want} does not resolve to a commit in this repository." >&2
    exit 1
fi

if [ "$t" = "$s" ]; then
    exit 0
fi

# `rev-list --parents` prints the commit followed by its parents.
parents=$(git rev-list --parents -n 1 "$t" | cut -d' ' -f2-)
if [ "$parents" = "$t" ]; then
    parents=""
fi
case "$parents" in
    "")
        echo "✗ ${ref} resolves to ${t}, a root commit, not ${s} or a tag-only commit on it." >&2
        exit 1
        ;;
    *" "*)
        echo "✗ ${ref} resolves to ${t}, a merge commit, not ${s} or a tag-only commit on it." >&2
        exit 1
        ;;
esac
if [ "$parents" != "$s" ]; then
    echo "✗ ${ref} resolves to ${t}, whose parent is ${parents}, not ${s}." >&2
    exit 1
fi

# Decide with pathspecs and exit codes, never by parsing path names: `--name-only` quotes
# unusual names (e.g. "web/dist/caf\303\251.js"), which a prefix match would misread.
# `:(top)` anchors to the repository root whatever the caller's directory, and
# `:(top,exclude)web/dist/` drops the bundle so only outside changes remain.
# has_diff <pathspec>...: exit 0 when S and T differ under the pathspecs, 1 when not.
has_diff() {
    _rc=0
    git diff --quiet --no-renames --no-ext-diff "$s" "$t" -- "$@" || _rc=$?
    case "$_rc" in
        0) return 1 ;;
        1) return 0 ;;
        *)
            echo "✗ git diff ${s} ${t} failed (exit ${_rc}); cannot check ${ref}." >&2
            exit 1
            ;;
    esac
}
if ! has_diff ':(top)'; then
    echo "✗ ${ref} resolves to ${t}, which changes nothing over ${s}; a tag-only commit must add web/dist/." >&2
    exit 1
fi
if has_diff ':(top)' ':(top,exclude)web/dist/'; then
    echo "✗ ${ref} resolves to ${t}, which changes paths outside web/dist/ over ${s}:" >&2
    git diff --no-renames --name-only "$s" "$t" -- ':(top)' ':(top,exclude)web/dist/' | sed 's/^/    /' >&2
    exit 1
fi
exit 0

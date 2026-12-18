#!/bin/sh
# Tests for release-tag-matches.sh and for `just release`'s existing-tag preflight that
# uses it. Run by `just lint-ci` (and so by `just check-ci`).
#
# Every case builds a throwaway repository. The predicate cases cover each pass and
# refuse rule: a tag-only commit adding only web/dist/ and a pre-change tag at S itself
# pass (including bundle filenames Git quotes); a tag whose parent is not S, a merge
# commit, a commit that also changes a path outside web/dist/, and a commit with an empty
# diff over S refuse. The `just release`
# cases run the real recipe against a bare local `origin` with a stubbed `gh` on PATH:
# a web/dist/-only bundle tag at HEAD's tag-only commit passes preflight and dispatches
# release-request.yml with sha=HEAD, and a tag at a non-matching commit refuses without
# dispatching.

set -eu

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH='' cd -- "$here/.." && pwd)
script="$here/release-tag-matches.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Isolate git from the caller's configuration (hooks, signing, templates).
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

# new_repo <dir>: a repository with one commit S holding a source file and web/dist/.gitkeep.
new_repo() {
    mkdir -p "$1/web/dist"
    git -C "$1" init --quiet -b main
    echo "package main" >"$1/main.go"
    : >"$1/web/dist/.gitkeep"
    git -C "$1" add -A
    git -C "$1" commit --quiet -m S
}

# bundle_commit <repo> <parent> [extra-path]: mint a tag-only commit on <parent> the way
# release-request.yml does — a scratch index seeded from the parent's tree, web/dist/
# added — optionally also changing <extra-path>. Prints the new commit.
bundle_commit() {
    _repo=$1
    _parent=$2
    _extra=${3:-}
    _idx="$tmp/index.$$"
    rm -f "$_idx"
    GIT_INDEX_FILE=$_idx git -C "$_repo" read-tree "$_parent"
    _blob=$(echo "<!doctype html>" | git -C "$_repo" hash-object -w --stdin)
    GIT_INDEX_FILE=$_idx git -C "$_repo" update-index --add --cacheinfo "100644,$_blob,web/dist/index.html"
    if [ -n "$_extra" ]; then
        _blob2=$(echo "changed" | git -C "$_repo" hash-object -w --stdin)
        GIT_INDEX_FILE=$_idx git -C "$_repo" update-index --add --cacheinfo "100644,$_blob2,$_extra"
    fi
    _tree=$(GIT_INDEX_FILE=$_idx git -C "$_repo" write-tree)
    rm -f "$_idx"
    git -C "$_repo" commit-tree "$_tree" -p "$_parent" -m "bundle"
}

# expect <want-exit> <label> <repo> <ref> <sha>
expect() {
    _got=0
    (cd "$3" && sh "$script" "$4" "$5") >"$tmp/out" 2>"$tmp/err" || _got=$?
    if [ "$_got" = "$1" ]; then
        ok
    else
        bad "$2: exit $_got, want $1 ($(cat "$tmp/err"))"
    fi
}

# --- predicate cases -------------------------------------------------------

r="$tmp/pred"
new_repo "$r"
s=$(git -C "$r" rev-parse HEAD)

t=$(bundle_commit "$r" "$s")
git -C "$r" tag -a v1.0.0 -m v1.0.0 "$t"
expect 0 "tag-only commit adding only web/dist/ (commit)" "$r" "$t" "$s"
expect 0 "tag-only commit adding only web/dist/ (annotated tag)" "$r" "refs/tags/v1.0.0" "$s"

# Git quotes non-ASCII paths in its default `--name-only` output. The predicate must
# still recognize this as a bundle-only change rather than parsing the quoted display.
t_quoted=$(bundle_commit "$r" "$s" "web/dist/café.js")
quoted=$(git -C "$r" -c core.quotePath=true diff --name-only "$s" "$t_quoted")
if printf '%s\n' "$quoted" | grep -Fq '"web/dist/caf\303\251.js"'; then
    ok
else
    bad "fixture did not produce a Git-quoted web/dist/ filename: $quoted"
fi
expect 0 "tag-only commit with a Git-quoted web/dist/ filename" "$r" "$t_quoted" "$s"

git -C "$r" tag -a v0.9.0 -m v0.9.0 "$s"
expect 0 "pre-change tag at S itself" "$r" "refs/tags/v0.9.0" "$s"

# Parent is not S: a bundle commit on a different commit.
echo "other" >"$r/other.txt"
git -C "$r" add other.txt
git -C "$r" commit --quiet -m other
o=$(git -C "$r" rev-parse HEAD)
t_other=$(bundle_commit "$r" "$o")
expect 1 "tag whose parent is not S" "$r" "$t_other" "$s"

# Merge commit: parents S and another commit, tree still S plus web/dist/.
tree=$(git -C "$r" rev-parse "$t^{tree}")
m=$(git -C "$r" commit-tree "$tree" -p "$s" -p "$o" -m merge)
expect 1 "merge commit" "$r" "$m" "$s"

# Also changes a path outside web/dist/.
t_extra=$(bundle_commit "$r" "$s" main.go)
expect 1 "commit also changing a path outside web/dist/" "$r" "$t_extra" "$s"

# A web/-prefixed path that is not under web/dist/ is outside it too.
t_prefix=$(bundle_commit "$r" "$s" web/distractor.txt)
expect 1 "commit changing web/distractor.txt" "$r" "$t_prefix" "$s"

# Empty diff over S.
stree=$(git -C "$r" rev-parse "$s^{tree}")
e=$(git -C "$r" commit-tree "$stree" -p "$s" -m empty)
expect 1 "commit with an empty diff over S" "$r" "$e" "$s"

# Root commit (no parent) with S plus web/dist/'s tree.
root_c=$(git -C "$r" commit-tree "$tree" -m root)
expect 1 "root commit" "$r" "$root_c" "$s"

expect 1 "unresolvable ref" "$r" refs/tags/v9.9.9 "$s"
expect 2 "usage error" "$r" "$t" ""
_got=0
(cd "$r" && sh "$script" "$t") >/dev/null 2>&1 || _got=$?
if [ "$_got" = 2 ]; then ok; else bad "missing argument: exit $_got, want 2"; fi

# --- `just release` preflight cases ----------------------------------------

if ! command -v just >/dev/null 2>&1; then
    echo "FAIL: just is not on PATH; the 'just release' regression cases need it." >&2
    fail=$((fail + 1))
else
    # release_repo <dir>: a clone of a bare origin with the real Justfile and release
    # scripts and a CHANGELOG whose newest dated section is 1.2.3 and whose
    # [Unreleased] is empty, pushed to origin/main.
    release_repo() {
        git init --quiet --bare -b main "$1.origin.git"
        mkdir -p "$1/scripts" "$1/web/dist"
        cp "$root/Justfile" "$1/Justfile"
        for f in release-version.sh changelog-section.sh github-repo-of.sh release-tag-matches.sh; do
            cp "$root/scripts/$f" "$1/scripts/$f"
        done
        cat >"$1/CHANGELOG.md" <<'EOF'
# Changelog

## [Unreleased]

## [1.2.3] - 2026-01-02

### Added

- A feature.
EOF
        : >"$1/web/dist/.gitkeep"
        git -C "$1" init --quiet -b main
        git -C "$1" add -A
        git -C "$1" commit --quiet -m "release 1.2.3"
        git -C "$1" remote add origin "$1.origin.git"
        git -C "$1" push --quiet origin main
    }

    mkdir -p "$tmp/bin"
    cat >"$tmp/bin/gh" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$GH_LOG"
EOF
    chmod +x "$tmp/bin/gh"

    # run_release <repo>: run `just release` there; sets rc and leaves output in $tmp/rel.*.
    run_release() {
        : >"$tmp/gh.log"
        rc=0
        (cd "$1" && GH_LOG="$tmp/gh.log" PATH="$tmp/bin:$PATH" just release) \
            >"$tmp/rel.out" 2>"$tmp/rel.err" || rc=$?
    }

    # Retry after a web/dist/-only bundle tag exists on origin: preflight passes and the
    # request is dispatched again with sha=HEAD (S, not the tag-only commit).
    rr="$tmp/rel-ok"
    release_repo "$rr"
    head=$(git -C "$rr" rev-parse HEAD)
    tb=$(bundle_commit "$rr" "$head")
    git -C "$rr" tag -a v1.2.3 -m v1.2.3 "$tb"
    git -C "$rr" push --quiet origin refs/tags/v1.2.3
    git -C "$rr" tag -d v1.2.3 >/dev/null
    run_release "$rr"
    if [ "$rc" = 0 ] && grep -qx "workflow run release-request.yml --ref main -f version=1.2.3 -f sha=$head" "$tmp/gh.log"; then
        ok
    else
        bad "just release retry with a bundle tag: exit $rc, gh calls: $(cat "$tmp/gh.log"), stderr: $(cat "$tmp/rel.err")"
    fi
    if git -C "$rr" rev-parse --verify --quiet refs/tags/v1.2.3 >/dev/null; then
        bad "just release preflight created a local v1.2.3 tag; the fetch must be read-only"
    else
        ok
    fi

    # A tag at a non-matching commit (a bundle commit that also changes a source file)
    # still refuses, without dispatching.
    rn="$tmp/rel-bad"
    release_repo "$rn"
    head=$(git -C "$rn" rev-parse HEAD)
    tn=$(bundle_commit "$rn" "$head" CHANGELOG.md)
    git -C "$rn" tag -a v1.2.3 -m v1.2.3 "$tn"
    git -C "$rn" push --quiet origin refs/tags/v1.2.3
    git -C "$rn" tag -d v1.2.3 >/dev/null
    run_release "$rn"
    if [ "$rc" = 1 ] && [ ! -s "$tmp/gh.log" ] && grep -q "already tagged at $tn" "$tmp/rel.err"; then
        ok
    else
        bad "just release with a non-matching tag: exit $rc, gh calls: $(cat "$tmp/gh.log"), stderr: $(cat "$tmp/rel.err")"
    fi
fi

if [ "$fail" -ne 0 ]; then
    echo "release-tag-matches: $fail failed, $pass passed" >&2
    exit 1
fi
echo "release-tag-matches: $pass passed"
